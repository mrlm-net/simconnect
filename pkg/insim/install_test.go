//go:build windows

package insim

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestInstall: the package written with its layout and manifest, an older
// copy replaced, a foreign folder of the same name left alone, Uninstall.
func TestInstall(t *testing.T) {
	pk := t.TempDir()
	if Installed(pk) != "" {
		t.Fatal("nothing installed yet")
	}
	if err := Install(pk); err != nil {
		t.Fatal(err)
	}
	// The current version again: left as it is.
	stale := filepath.Join(Dir(pk), "old.txt")
	_ = os.WriteFile(stale, []byte("x"), 0o644)
	if err := Install(pk); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatal("the current version was written again")
	}
	// Another version: replaced whole.
	man := filepath.Join(Dir(pk), "manifest.json")
	old, _ := os.ReadFile(man)
	_ = os.WriteFile(man, []byte(strings.Replace(string(old), `"package_version": "`+PackageVersion+`"`, `"package_version": "0.9.0"`, 1)), 0o644)
	if Installed(pk) != "0.9.0" {
		t.Fatalf("the test's old version not written: %q", Installed(pk))
	}
	if err := Install(pk); err != nil {
		t.Fatal(err)
	}
	if Installed(pk) != PackageVersion {
		t.Fatalf("installed %q, want %q", Installed(pk), PackageVersion)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("another version's files must go")
	}
	js, err := os.ReadFile(filepath.Join(Dir(pk), filepath.FromSlash(ScriptPath)))
	if err != nil || !strings.Contains(string(js), AskEvent) {
		t.Fatalf("script: %v", err)
	}
	var layout struct {
		Content []struct{ Path string }
	}
	b, _ := os.ReadFile(filepath.Join(Dir(pk), "layout.json"))
	var paths []string
	if json.Unmarshal(b, &layout) == nil {
		for _, c := range layout.Content {
			paths = append(paths, c.Path)
		}
	}
	want := []string{HandlersPath + "/facility.js", HandlersPath + "/metar.js", HandlersPath + "/simvar.js", HandlersPath + "/weather.js", ScriptPath}
	slices.Sort(paths)
	if !slices.Equal(paths, want) {
		t.Fatalf("layout %v, want %v", paths, want)
	}
	for _, p := range want {
		if _, err := os.Stat(filepath.Join(Dir(pk), filepath.FromSlash(p))); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	m, _ := os.ReadFile(filepath.Join(Dir(pk), "manifest.json"))
	if strings.Contains(string(m), "{VERSION}") || strings.Contains(string(m), "{SIZE}") || !strings.Contains(string(m), packageTitle) {
		t.Fatalf("manifest: %s", m)
	}
	if err := Uninstall(pk); err != nil || Installed(pk) != "" {
		t.Fatalf("uninstall: %v, %q", err, Installed(pk))
	}

	// Another package in a folder of the same name stays.
	other := filepath.Join(Dir(pk), "manifest.json")
	_ = os.MkdirAll(filepath.Dir(other), 0o755)
	_ = os.WriteFile(other, []byte(`{"title":"someone else's","package_version":"9"}`), 0o644)
	if err := Install(pk); !errors.Is(err, ErrForeignFolder) {
		t.Fatalf("install over a foreign folder: %v", err)
	}
	if err := Uninstall(pk); !errors.Is(err, ErrForeignFolder) {
		t.Fatalf("uninstall of a foreign folder: %v", err)
	}
	if Installed(pk) != "9" {
		t.Fatal("the foreign package was touched")
	}
}

func script(t *testing.T, p string) string {
	t.Helper()
	b, err := files.ReadFile("package/" + p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestScriptContract: the core uses the Go side's events and version,
// answers by Coherent.call, re-listens every 20 s, says hello, has ping,
// and lists exactly the handler files there are; each handler file
// registers its own name at the version its Go wrapper needs.
func TestScriptContract(t *testing.T) {
	core := script(t, ScriptPath)
	for _, s := range []string{
		"'" + AskEvent + "'", "'" + AnswerEvent + "'",
		fmt.Sprintf("var VERSION = %d;", ProtocolVersion),
		"Coherent.call('COMM_BUS_SIMCONNECT_CALLBACK', ANSWER",
		"setInterval(listen, 20000)",
		"kind: 'hello'",
		"register('" + Ping + "', 1,",
		"code: '" + CodeUnknownHandler + "'",
	} {
		if !strings.Contains(core, s) {
			t.Errorf("core lacks %q", s)
		}
	}
	m := regexp.MustCompile(`var HANDLERS = \[([^\]]*)\];`).FindStringSubmatch(core)
	if m == nil {
		t.Fatal("no HANDLERS list")
	}
	var listed []string
	for _, s := range strings.Split(m[1], ",") {
		listed = append(listed, strings.Trim(strings.TrimSpace(s), "'"))
	}
	ents, _ := files.ReadDir("package/" + HandlersPath)
	var present []string
	for _, e := range ents {
		present = append(present, strings.TrimSuffix(e.Name(), ".js"))
	}
	slices.Sort(listed)
	if !slices.Equal(listed, present) {
		t.Fatalf("listed %v, files %v", listed, present)
	}
	// The handlers each file registers, at the versions their Go wrappers
	// need (weather, metar and facility check theirs in their packages).
	registers := map[string][]string{SimVarHandler: {SimVarHandler}, "weather": {"weather"}, "metar": {"metar"}, "facility": {"airport", "magvar", "boundaries"}}
	reg := regexp.MustCompile(`\breg(?:ister)?\('([a-zA-Z]+)', \d+,`)
	for _, file := range present {
		want, ok := registers[file]
		if !ok {
			t.Errorf("handler file %s: not known to this test", file)
			continue
		}
		var got []string
		for _, m := range reg.FindAllStringSubmatch(script(t, HandlersPath+"/"+file+".js"), -1) {
			got = append(got, m[1])
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s.js registers %v, want %v", file, got, want)
		}
	}
	if sv := script(t, HandlersPath+"/simvar.js"); !strings.Contains(sv, fmt.Sprintf("register('%s', %d,", SimVarHandler, SimVarVersion)) {
		t.Errorf("simvar.js not at version %d", SimVarVersion)
	}
	sv := script(t, HandlersPath+"/simvar.js")
	for _, s := range []string{fmt.Sprintf("var MAX_WAIT = %d;", MaxWaitMs), "s.op === '" + OpGet + "'", "s.op === '" + OpSet + "'", "s.op === '" + OpWait + "'"} {
		if !strings.Contains(sv, s) {
			t.Errorf("simvar lacks %q", s)
		}
	}
}
