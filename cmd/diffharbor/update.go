package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

// releases is where install.sh and update download the binaries; DIFFHARBOR_DOWNLOAD replaces it (a mirror, a test).
func releases() string {
	return cmp.Or(os.Getenv("DIFFHARBOR_DOWNLOAD"), "https://github.com/marcomaiermm/DiffHarbor/releases/latest/download")
}

// update replaces the binary exe with the latest release's, as install.sh does: checked against checksums.txt.
func update(exe string) error {
	asset := "diffharbor-" + runtime.GOOS + "-" + runtime.GOARCH
	sums, err := download(releases() + "/checksums.txt")
	if err != nil {
		return err
	}
	want := ""
	for l := range strings.SplitSeq(string(sums), "\n") {
		if f := strings.Fields(l); len(f) == 2 && strings.TrimPrefix(f[1], "*") == asset {
			want = f[0]
		}
	}
	if want == "" {
		return fmt.Errorf("checksums.txt has no %s", asset)
	}
	if b, err := os.ReadFile(exe); err == nil && sum(b) == want { //nolint:gosec // our own binary
		fmt.Println("diffharbor", version, "is the latest")
		return nil
	}
	bin, err := download(releases() + "/" + asset)
	if err != nil {
		return err
	}
	if sum(bin) != want {
		return fmt.Errorf("%s: checksum mismatch, not installed", asset)
	}
	tmp := exe + ".new" // beside it: the rename stays on one file system
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return err
	}
	fmt.Println("updated", exe)
	return nil
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// download is url's body: a release asset, after GitHub's redirect.
func download(url string) ([]byte, error) {
	c := http.Client{Timeout: 5 * time.Minute}
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}
