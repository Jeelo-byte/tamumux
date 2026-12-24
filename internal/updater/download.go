package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxArtifactBytes = 512 << 20 // 512 MiB

func (u *Updater) fetchBytes(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	if err := validateFetchURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tamumux-updater")
	resp, err := u.fetchClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", rawURL, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit+1))
}

func (u *Updater) fetchClient() *http.Client {
	base := u.httpClient
	if base == nil {
		base = http.DefaultClient
	}
	c := *base
	prev := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := checkRedirect(req, via); err != nil {
			return err
		}
		if prev != nil {
			return prev(req, via)
		}
		return nil
	}
	return &c
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 redirects")
	}
	if req == nil || req.URL == nil {
		return fmt.Errorf("invalid redirect")
	}
	return validateRedirectURL(req.URL.String())
}

func validateFetchURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(parsed.Hostname()) {
			return nil
		}
		return fmt.Errorf("refusing non-loopback HTTP url %s", rawURL)
	default:
		return fmt.Errorf("unsupported url scheme %q", parsed.Scheme)
	}
}

func validateRedirectURL(rawURL string) error {
	if err := validateFetchURL(rawURL); err != nil {
		return err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid redirect url: %w", err)
	}
	host := strings.ToLower(parsed.Hostname())
	if isLoopbackHost(host) {
		return nil
	}
	switch host {
	case "github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com":
		if strings.ToLower(parsed.Scheme) != "https" {
			return fmt.Errorf("refusing non-HTTPS redirect to %s", host)
		}
		return nil
	default:
		return fmt.Errorf("refusing redirect to host %q", host)
	}
}

func isLoopbackHost(host string) bool {
	if host == "127.0.0.1" || host == "localhost" || host == "::1" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func (u *Updater) downloadAndVerify(ctx context.Context, art Artifact, dest string) error {
	if looksLikeRemoteScript(art.Filename) {
		return fmt.Errorf("%w: %s", ErrRemoteScript, art.Filename)
	}
	if art.Size <= 0 || art.Size > maxArtifactBytes {
		return fmt.Errorf("%w: unreasonable artifact size %d", ErrChecksumMismatch, art.Size)
	}
	if err := validateFetchURL(art.URL); err != nil {
		return err
	}
	// Retrying an interrupted install can reuse a complete, verified download.
	if info, err := os.Lstat(dest); err == nil && info.Mode().IsRegular() && info.Size() == art.Size && verifyFileSHA256(dest, art.SHA256) == nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, art.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "tamumux-updater")
	resp, err := u.fetchClient().Do(req)
	if err != nil {
		return fmt.Errorf("download artifact: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download artifact: status %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp := dest + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, art.Size+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("download artifact: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if written != art.Size {
		_ = os.Remove(tmp)
		return fmt.Errorf("%w: got %d bytes, want %d (truncated or interrupted download)", ErrChecksumMismatch, written, art.Size)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(sum, art.SHA256) {
		_ = os.Remove(tmp)
		return fmt.Errorf("%w: sha256 got %s want %s", ErrChecksumMismatch, sum, art.SHA256)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(dest)
		if err2 := os.Rename(tmp, dest); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

func extractBinaries(archivePath, destDir string, names []string) ([]string, error) {
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return nil, err
	}
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return extractZipBinaries(archivePath, destDir, names)
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		return extractTarGzBinaries(archivePath, destDir, names)
	default:
		return nil, ErrNativePackage
	}
}

func extractZipBinaries(archivePath, destDir string, names []string) ([]string, error) {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	defer r.Close()
	var extracted []string
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !isSafeArchivePath(f.Name) {
			return nil, fmt.Errorf("zip slip rejected: %s", f.Name)
		}
		base := filepath.Clean(strings.ReplaceAll(f.Name, "\\", "/"))
		if looksLikeRemoteScript(base) {
			continue
		}
		if !slices.Contains(names, base) {
			continue
		}
		target := filepath.Join(destDir, base)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return nil, err
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
		if err != nil {
			rc.Close()
			return nil, err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		extracted = append(extracted, target)
	}
	if len(extracted) == 0 {
		return nil, fmt.Errorf("archive contained none of the expected binaries")
	}
	return extracted, nil
}

func extractTarGzBinaries(archivePath, destDir string, names []string) ([]string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var extracted []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if !isSafeArchivePath(hdr.Name) {
			return nil, fmt.Errorf("tar slip rejected: %s", hdr.Name)
		}
		base := filepath.Clean(strings.ReplaceAll(hdr.Name, "\\", "/"))
		if looksLikeRemoteScript(base) {
			continue
		}
		if !slices.Contains(names, base) {
			continue
		}
		target := filepath.Join(destDir, base)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return nil, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
		if err != nil {
			return nil, err
		}
		_, copyErr := io.Copy(out, tr)
		closeErr := out.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		extracted = append(extracted, target)
	}
	if len(extracted) == 0 {
		return nil, fmt.Errorf("archive contained none of the expected binaries")
	}
	return extracted, nil
}
