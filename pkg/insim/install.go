//go:build windows
// +build windows

package insim

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Folder is the package's folder in the Community folder.
const Folder = "mrlm-simconnect-insim"

// PackageVersion is the package's version; Install replaces another.
const PackageVersion = "1.0.0"

// packageTitle is the manifest's title: Install replaces only a folder
// holding it.
const packageTitle = "simconnect in-sim add-ons"

// ScriptPath is the core script's path in the package; HandlersPath the
// folder of the handler files beside it (<name>.js each, listed in the
// core's HANDLERS).
const (
	ScriptPath   = "html_ui/efb_ui/efb_apps/mrlm_insim/mrlm_insim.js"
	HandlersPath = "html_ui/efb_ui/efb_apps/mrlm_insim/handlers"
)

//go:embed package
var files embed.FS

// ErrForeignFolder: the Community folder has a Folder that is not this
// package; Install leaves it alone.
var ErrForeignFolder = errors.New("insim: the package folder holds another package")

// Dir is the package's folder under packages (addons.Install.Packages,
// the sim's InstalledPackagesPath).
func Dir(packages string) string {
	return filepath.Join(packages, "Community", Folder)
}

// Installed is the version installed under packages, "" none ("?" a
// manifest without one).
func Installed(packages string) string {
	m, ok := readManifest(packages)
	if !ok {
		return ""
	}
	if m.Version == "" {
		return "?"
	}
	return m.Version
}

type manifest struct {
	Title   string `json:"title"`
	Version string `json:"package_version"`
}

func readManifest(packages string) (manifest, bool) {
	b, err := os.ReadFile(filepath.Join(Dir(packages), "manifest.json"))
	if err != nil {
		return manifest{}, false
	}
	var m manifest
	_ = json.Unmarshal(b, &m)
	return m, true
}

// Install writes the package into the Community folder under packages
// (addons.Find().Packages). A copy of another version (older or newer) is
// replaced whole; the current version is left as it is. The sim loads the
// package with its next start; install with the sim closed.
func Install(packages string) error {
	if packages == "" {
		return errors.New("insim: no packages folder")
	}
	dir := Dir(packages)
	if _, err := os.Stat(dir); err == nil {
		m, _ := readManifest(packages)
		if m.Title != packageTitle {
			return fmt.Errorf("%w: %s", ErrForeignFolder, dir)
		}
		if m.Version == PackageVersion {
			return nil // current
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	type entry struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
		Date int64  `json:"date"`
	}
	// The date as the sim writes it: a Windows FILETIME.
	date := time.Now().UnixNano()/100 + 116444736000000000
	var content []entry
	var total int64
	err := fs.WalkDir(files, "package", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == "package/manifest.json" {
			return err
		}
		b, err := files.ReadFile(p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, "package/")
		if err := write(filepath.Join(dir, filepath.FromSlash(rel)), b); err != nil {
			return err
		}
		content = append(content, entry{Path: strings.ToLower(rel), Size: int64(len(b)), Date: date})
		total += int64(len(b))
		return nil
	})
	if err != nil {
		return err
	}
	layout, _ := json.MarshalIndent(map[string]any{"content": content}, "", "  ")
	if err := write(filepath.Join(dir, "layout.json"), layout); err != nil {
		return err
	}
	m, err := files.ReadFile("package/manifest.json")
	if err != nil {
		return err
	}
	m = []byte(strings.NewReplacer("{VERSION}", PackageVersion, "{SIZE}", fmt.Sprint(total+int64(len(layout)))).Replace(string(m)))
	return write(filepath.Join(dir, "manifest.json"), m)
}

// Uninstall removes the package from under packages (none: nil).
func Uninstall(packages string) error {
	dir := Dir(packages)
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	if m, _ := readManifest(packages); m.Title != packageTitle {
		return fmt.Errorf("%w: %s", ErrForeignFolder, dir)
	}
	return os.RemoveAll(dir)
}

func write(name string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return os.WriteFile(name, b, 0o644)
}
