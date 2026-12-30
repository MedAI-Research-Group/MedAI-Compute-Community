package devcomponents

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
)

const origin = "https://vscode.download.prss.microsoft.com/dbazure/download/stable/"

var archives = [2]string{"vscode_cli_alpine_x64_cli.tar.gz", "vscode-server-linux-x64.tar.gz"}
var limits = [2]int64{32 << 20, 350 << 20}
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var invalid = errors.New("invalid component archive")
var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func matches(path, sum string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return err == nil && hex.EncodeToString(h.Sum(nil)) == sum
}

func download(ctx context.Context, stage, id string) (manifest, int64, error) {
	m := manifest{Commit: id}
	var total int64
	if !Valid(id) {
		return m, 0, invalid
	}
	for i, name := range archives {
		path := filepath.Join(stage, name)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+id+"/"+name, nil)
		if err != nil {
			return m, 0, err
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := client.Do(req)
		if err != nil {
			return m, 0, err
		}
		sum, n, err := storeArchive(path, resp, limits[i])
		resp.Body.Close()
		if err != nil {
			return m, 0, err
		}
		m.SHA256[i] = sum
		total += n
		v, err := inspect(path, id, i == 0)
		if err != nil {
			return m, 0, err
		}
		if i == 1 {
			m.Version = v
		}
	}
	return m, total, nil
}

func storeArchive(path string, resp *http.Response, limit int64) (string, int64, error) {
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
		return "", 0, invalid
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, limit+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil || n == 0 || n > limit || (resp.ContentLength >= 0 && n != resp.ContentLength) {
		return "", 0, invalid
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// Never extract packages on the host. Check stable build metadata and both
// executables, bounding the decompressed input even if the CDN returns junk.
func inspect(path, id string, cli bool) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	r := &io.LimitedReader{R: gz, N: 1 << 30}
	tr := tar.NewReader(r)
	var version, commit, quality string
	var executable bool
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if cli && h.Name == "code" || !cli && h.Name == "vscode-server-linux-x64/bin/code-server" {
			executable = h.Size > 0 && h.Mode&0111 != 0
		}
		if !cli && (h.Name == "vscode-server-linux-x64/package.json" || h.Name == "vscode-server-linux-x64/product.json") {
			var fields struct{ Commit, Quality, Version string }
			if h.Size > 4<<20 || json.NewDecoder(tr).Decode(&fields) != nil {
				return "", invalid
			}
			if h.Name == "vscode-server-linux-x64/package.json" {
				version = fields.Version
			} else {
				commit, quality = fields.Commit, fields.Quality
			}
		}
	}
	if _, err = io.Copy(io.Discard, r); err != nil || r.N == 0 || !executable || (!cli && (commit != id || quality != "stable" || !versionPattern.MatchString(version))) {
		return "", invalid
	}
	return version, nil
}
