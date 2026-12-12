package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

func decodeJSON(r io.Reader, v any) error { return json.NewDecoder(r).Decode(v) }

var dlClient = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           smartDial,
	TLSHandshakeTimeout:   15 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
}}

// smartDial works around networks that block some of Google's server
// addresses: when every address of a Google download host fails, it connects
// through the servers behind www.google.com instead, which serve the same
// files (TLS still verifies the real host name).
func smartDial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := d.DialContext(ctx, network, addr)
	if err == nil {
		return conn, nil
	}
	host, port, _ := net.SplitHostPort(addr)
	if !strings.HasSuffix(host, ".google.com") && !strings.HasSuffix(host, ".gvt1.com") || host == "www.google.com" {
		return nil, err
	}
	ips, rerr := net.DefaultResolver.LookupHost(ctx, "www.google.com")
	if rerr != nil {
		return nil, err
	}
	for _, ip := range ips {
		if c, e := d.DialContext(ctx, network, net.JoinHostPort(ip, port)); e == nil {
			logger.Printf("reached %s through %s", host, ip)
			return c, nil
		}
	}
	return nil, err
}

// verify checks a downloaded file against the published checksum.
func verify(p *Pkg, path string) (bool, error) {
	var h hash.Hash
	var want string
	switch {
	case p.SHA256 != "":
		h, want = sha256.New(), p.SHA256
	case p.SHA1 != "":
		h, want = sha1.New(), p.SHA1
	default:
		return true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want), nil
}

// download fetches p into dest, resuming partial files and switching mirrors
// on failure. A connection that stalls for a minute is dropped and resumed.
func download(ctx context.Context, p *Pkg, dest string, prog func(done, total int64)) error {
	if p.SHA1 != "" || p.SHA256 != "" {
		if st, err := os.Stat(dest); err == nil && (p.Size == 0 || st.Size() == p.Size) {
			if ok, _ := verify(p, dest); ok {
				return nil
			}
		}
	}
	part := dest + ".part"
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		url := p.URLs[attempt%len(p.URLs)]
		err := downloadOnce(ctx, url, part, p.Size, prog)
		if err == nil {
			{
				ok, err := verify(p, part)
				if err != nil {
					return err
				}
				if !ok {
					os.Remove(part)
					lastErr = fmt.Errorf("%s was damaged in transfer (checksum mismatch)", p.Archive)
					continue
				}
			}
			return os.Rename(part, dest)
		}
		lastErr = err
		logger.Printf("download %s attempt %d: %v", url, attempt+1, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(2+attempt*2) * time.Second):
		}
	}
	return fmt.Errorf("download of %s failed: %v", p.Archive, lastErr)
}

func downloadOnce(ctx context.Context, url, part string, size int64, prog func(done, total int64)) error {
	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
	}
	if size > 0 && have > size {
		os.Remove(part)
		have = 0
	}
	if size > 0 && have == size {
		return nil
	}
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	req, _ := http.NewRequestWithContext(c, "GET", url, nil)
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := dlClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch {
	case resp.StatusCode == http.StatusPartialContent && have > 0:
		flags |= os.O_APPEND
	case resp.StatusCode == http.StatusOK:
		have = 0
		flags |= os.O_TRUNC
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		os.Remove(part)
		return errors.New("server refused resume, restarting")
	default:
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	total := size
	if total == 0 && resp.ContentLength > 0 {
		total = have + resp.ContentLength
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	stop := make(chan struct{})
	defer close(stop)
	go func() { // stall watchdog
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if time.Since(time.Unix(0, last.Load())) > 60*time.Second {
					cancel()
					return
				}
			}
		}
	}()

	buf := make([]byte, 256<<10)
	done := have
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			last.Store(time.Now().UnixNano())
			if prog != nil {
				prog(done, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			if c.Err() != nil && ctx.Err() == nil {
				return errors.New("connection stalled")
			}
			return rerr
		}
	}
	if size > 0 && done != size {
		return fmt.Errorf("got %d of %d bytes", done, size)
	}
	return nil
}

// safeJoin refuses archive entries that would escape the target folder.
func safeJoin(root, name string) (string, error) {
	p := filepath.Join(root, filepath.FromSlash(name))
	if p != root && !strings.HasPrefix(p, root+string(os.PathSeparator)) {
		return "", fmt.Errorf("unsafe path in archive: %s", name)
	}
	return p, nil
}

// topFolder returns "name/" when every entry sits inside one folder.
func topFolder(names []string) string {
	top := ""
	for _, n := range names {
		n = strings.TrimPrefix(strings.ReplaceAll(n, "\\", "/"), "./")
		i := strings.Index(n, "/")
		if i <= 0 {
			if n == "" {
				continue
			}
			return "" // a file at the root
		}
		if top == "" {
			top = n[:i+1]
		} else if n[:i+1] != top {
			return ""
		}
	}
	return top
}

// stripName removes the archive's top folder; "" means skip the entry.
func stripName(name, top string) string {
	name = strings.TrimPrefix(strings.ReplaceAll(name, "\\", "/"), "./")
	return strings.TrimPrefix(name, top)
}

func extractZip(src, dst string, prog func(done, total int64)) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	var total, done int64
	var names []string
	for _, f := range zr.File {
		total += int64(f.UncompressedSize64)
		names = append(names, f.Name)
	}
	top := topFolder(names)
	for _, f := range zr.File {
		name := stripName(f.Name, top)
		if name == "" {
			continue
		}
		path, err := safeJoin(dst, name)
		if err != nil {
			return err
		}
		mode := f.Mode()
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		if mode&os.ModeSymlink != 0 {
			target, _ := io.ReadAll(rc)
			rc.Close()
			os.Remove(path)
			if err := os.Symlink(string(target), path); err != nil {
				return err
			}
			continue
		}
		perm := mode.Perm() | 0o600
		out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			rc.Close()
			return err
		}
		n, err := io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return err
		}
		done += n
		if prog != nil {
			prog(done, total)
		}
	}
	return nil
}

func extractTarGz(src, dst string, prog func(done, total int64)) error {
	open := func() (*tar.Reader, func(), error) {
		f, err := os.Open(src)
		if err != nil {
			return nil, nil, err
		}
		gz, err := gzip.NewReader(f)
		if err != nil {
			f.Close()
			return nil, nil, err
		}
		return tar.NewReader(gz), func() { f.Close() }, nil
	}
	// first pass: find the common top folder
	tr, closeF, err := open()
	if err != nil {
		return err
	}
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			closeF()
			return err
		}
		names = append(names, h.Name)
	}
	closeF()
	top := topFolder(names)
	tr, closeF, err = open()
	if err != nil {
		return err
	}
	defer closeF()
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := stripName(h.Name, top)
		if name == "" {
			continue
		}
		path, err := safeJoin(dst, name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(path, 0o755)
		case tar.TypeSymlink:
			os.MkdirAll(filepath.Dir(path), 0o755)
			os.Remove(path)
			os.Symlink(h.Linkname, path)
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(path), 0o755)
			out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode).Perm()|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			out.Close()
			if err != nil {
				return err
			}
		}
	}
}

// extractInto unpacks archive (without its top folder) into target.
func extractInto(archive, target string, prog func(done, total int64)) error {
	tmp := target + ".unpacking"
	os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	var err error
	if strings.HasSuffix(archive, ".tar.gz") {
		err = extractTarGz(archive, tmp, prog)
	} else {
		err = extractZip(archive, tmp, prog)
	}
	if err != nil {
		os.RemoveAll(tmp)
		return err
	}
	os.RemoveAll(target)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	return nil
}
