//go:build windows

package insim

import (
	"fmt"
	"io/fs"
	"path"
	"strings"
	"testing"
)

const appDir = "package/html_ui/efb_ui/efb_apps/mrlm_insim"

// The EFB loads every script in the app folder itself, and the core loads
// the handlers too (seen live, MSFS 2024: each handler twice in
// document.scripts). A handler that ran twice registered the sim's
// facility listener twice, and its boundary searches went unanswered. Each
// handler file must therefore start by asking the core whether it runs.
func TestHandlersRunOnce(t *testing.T) {
	names, err := fs.Glob(files, appDir+"/handlers/*.js")
	if err != nil || len(names) == 0 {
		t.Fatalf("handlers: %v, %v", names, err)
	}
	for _, n := range names {
		b, err := fs.ReadFile(files, n)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(path.Base(n), ".js")
		body := strings.ReplaceAll(string(b), "\r\n", "\n")
		start := strings.Index(body, "(function () {\n\t'use strict';\n")
		if start < 0 {
			t.Fatalf("%s: no IIFE start", n)
		}
		rest := body[start+len("(function () {\n\t'use strict';\n"):]
		guard := "if (!window.__mrlmInsim || !window.__mrlmInsim.once('" + name + "')) return;"
		code := firstCodeLine(rest)
		if code != guard {
			t.Errorf("%s: first statement %q, want %q", n, code, guard)
		}
	}
}

// One ask stuck on a sim call must not hold up the asks after it: the core
// answers it as timed out, and the facility handler times its search
// session too.
func TestCoreWatchesEachAsk(t *testing.T) {
	core, err := fs.ReadFile(files, appDir+"/mrlm_insim.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"var ASK_WAIT = ", "code: 'timeout'", "clearTimeout(watch);", "once: once"} {
		if !strings.Contains(string(core), want) {
			t.Errorf("core: no %q", want)
		}
	}
	fac, err := fs.ReadFile(files, appDir+"/handlers/facility.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fac), "timed(Coherent.call('START_NEAREST_SEARCH_SESSION'") {
		t.Error("facility: the search session is not timed")
	}
}

// One Coherent.call of several MB is lost (a 3.9 MB boundaries answer,
// live): the core sends an answer over PART_SIZE (the Go side's PartSize)
// in parts of that many characters, with no "id" (an older client leaves
// them alone), cut between surrogate pairs, and its resend sends the
// stored answer, so every part, again. Text check: CI has no node
// (facility's TestCoreBoundariesInParts runs the script where node is).
func TestCoreSendsParts(t *testing.T) {
	b, err := fs.ReadFile(files, appDir+"/mrlm_insim.js")
	if err != nil {
		t.Fatal(err)
	}
	core := string(b)
	for _, want := range []string{
		fmt.Sprintf("var PART_SIZE = %d;", PartSize),
		"if (s.length <= PART_SIZE || !o.id) {",
		"var parts = slices(s, PART_SIZE);",
		"call(JSON.stringify({ kind: '" + KindPart + "', partOf: o.id, handler: o.handler, version: VERSION, part: i, parts: parts.length, data: d }));",
		"if (end < s.length && end - at > 1 && c >= 0xd800 && c <= 0xdbff) end--;",
		"if (s.answer) send(s.answer);",
		"send(a);",
	} {
		if !strings.Contains(core, want) {
			t.Errorf("core lacks %q", want)
		}
	}
	if n := strings.Count(core, "Coherent.call('COMM_BUS_SIMCONNECT_CALLBACK'"); n != 1 {
		t.Errorf("%d answer calls, want 1 (call)", n)
	}
}

func firstCodeLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "//") {
			continue
		}
		return l
	}
	return ""
}
