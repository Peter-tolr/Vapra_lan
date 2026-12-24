package startcli

import (
	"io"
	"strings"
	"testing"
)

func TestStartBrowserOptInDefaults(t *testing.T) {
	dir := t.TempDir()
	base := []string{"-dir", dir}
	o, err := parse(base, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if o.openPage || shouldOpenPage(o.openPage, o.noOpen) {
		t.Fatal("start must not opt into opening a browser by default")
	}
	o, err = parse(append(base, "-open-page"), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !o.openPage || !shouldOpenPage(o.openPage, o.noOpen) {
		t.Fatal("-open-page must explicitly opt into opening the management page")
	}
	if _, err := parse(append(base, "-open-page", "-no-open"), io.Discard); err == nil || !strings.Contains(err.Error(), "-open-page") {
		t.Fatalf("-open-page conflicts with legacy -no-open: %v", err)
	}
	if shouldOpenPage(false, true) {
		t.Fatal("legacy -no-open must keep its old opt-out meaning")
	}
}
