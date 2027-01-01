//go:build e2e

package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const version = "0.4.0"

// checksums are the SHA-256 of the release archives, from checksums.txt of
// v0.4.0.
var checksums = map[string]string{
	"linux_amd64":  "e548a7687862bbfb8e72bc58911f34489ad957a91f1feb3759b5d5b8fcedb64d",
	"linux_arm64":  "6c199c431f3cfce895553f877fc674dd654eabf0b94454e006ecca77d80fc073",
	"darwin_amd64": "13e03d40c3105d14889a5d40558fe92a4737b3732e6a40b3db0d16d1614c05ef",
	"darwin_arm64": "48cf6551ddc968430adca2674fd31b74d5ab0f405f7f03aa1c2f35c222672ac5",
}

// install puts the angelia binary in dir. The release archive is downloaded
// once into the user's cache directory and checked on every use.
func install(t *testing.T, dir string) string {
	t.Helper()
	platform := runtime.GOOS + "_" + runtime.GOARCH
	want, ok := checksums[platform]
	if !ok {
		t.Fatalf("angelia has no release for %s", platform)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(cache, "angelia-agent-e2e", fmt.Sprintf("angelia_%s_%s.tar.gz", version, platform))
	data, err := os.ReadFile(archive)
	if errors.Is(err, os.ErrNotExist) {
		data = download(t, "https://github.com/angelia-dev/angelia/releases/download/v"+version+"/"+filepath.Base(archive))
	} else if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
		t.Fatalf("checksum of %s is %x, want %s", filepath.Base(archive), sum, want)
	}
	if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		t.Fatal(err)
	}

	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err != nil {
			t.Fatalf("angelia is not in the archive: %v", err)
		}
		if h.Name != "angelia" {
			continue
		}
		bin, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "angelia")
		if err := os.WriteFile(path, bin, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
}

func download(t *testing.T, url string) []byte {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("download %s: %s %v", url, resp.Status, err)
	}
	return data
}
