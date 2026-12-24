package sendpc

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeFolderFixture(t *testing.T, base string) (string, map[string]string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), base)
	if err := os.MkdirAll(filepath.Join(root, "空目录"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "子 目录", "深"), 0700); err != nil {
		t.Fatal(err)
	}
	small := []byte("Unicode 内容")
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "子 目录", "深", "é.txt"), small, 0600); err != nil {
		t.Fatal(err)
	}
	return root, map[string]string{"hello.txt": "hello", "子 目录/深/é.txt": string(small)}
}

func zipEntries(t *testing.T, path string) (map[string]string, error) {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out := make(map[string]string)
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			out[f.Name] = "<dir>"
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out, nil
}

func TestSendFolderZipEndToEndTotalsProgressAndCleanup(t *testing.T) {
	srv, _ := startTestSend(t, 64<<20)
	root, small := makeFolderFixture(t, "资料 集")
	large := make([]byte, 24<<20)
	for i := range large {
		large[i] = byte((i*73 + i/11 + 17) % 251)
	}
	if err := os.WriteFile(filepath.Join(root, "large.bin"), large, 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{root})
	deadline := time.Now().Add(10 * time.Second)
	seenPacking := false
	var ready Snapshot
	for {
		sn := srv.Snapshot()
		if len(sn.Items) == 1 && sn.Items[0].State == "packing" {
			seenPacking = true
		}
		if len(sn.Items) == 1 && sn.Items[0].Kind == "folder" && sn.Items[0].archivePath != "" && sn.Items[0].State == "queued" {
			ready = sn
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("folder ZIP not ready: %+v", sn)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !seenPacking {
		t.Fatal("never observed packing state")
	}
	it := ready.Items[0]
	if it.Name != "资料 集.zip" || it.OriginalName != "资料 集" || it.Kind != "folder" {
		t.Fatalf("folder metadata=%+v", it)
	}
	if it.ArchiveProgress != 100 || it.ArchiveBytes != it.Size || it.Size <= 0 {
		t.Fatalf("archive progress/size=%+v", it)
	}
	if st, err := os.Stat(it.archivePath); err != nil || st.Size() != it.Size {
		t.Fatalf("temp zip stat err=%v st=%v size=%d", err, st, it.Size)
	}
	entries, err := zipEntries(t, it.archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if entries["资料 集/"] != "<dir>" || entries["资料 集/空目录/"] != "<dir>" || entries["资料 集/子 目录/深/"] != "<dir>" {
		t.Fatalf("directories missing: %#v", entries)
	}
	for k, v := range small {
		if entries["资料 集/"+k] != v {
			t.Fatalf("entry %q=%q want %q", k, entries["资料 集/"+k], v)
		}
	}
	if got := entries["资料 集/large.bin"]; got != string(large) {
		t.Fatalf("large entry len=%d want %d", len(got), len(large))
	}
	oldArchive := it.archivePath
	c := dialTest(t, srv)
	r := newSimReceiver(t, c, t.TempDir())
	r.collect(t, 30*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 1 && sn.Items[0].State == "done" })
	snap := srv.Snapshot()
	if len(r.receipts) != 1 || r.receipts[0].name != "资料 集.zip" || snap.Items[0].SavedName != "资料 集.zip" {
		t.Fatalf("receipts=%+v item=%+v", r.receipts, snap.Items[0])
	}
	if _, err := os.Stat(oldArchive); !os.IsNotExist(err) {
		t.Fatalf("temporary ZIP survived success: %v", err)
	}
	if names, err := os.ReadDir(srv.StagingDir()); err != nil || len(names) != 0 {
		t.Fatalf("staging after success=%v err=%v", names, err)
	}
	_, err = zipEntries(t, r.receipts[0].path)
	if err != nil {
		t.Fatalf("delivered ZIP invalid: %v", err)
	}
}

func TestFolderZipNameCollisionsAndPhoneExistingFile(t *testing.T) {
	srv, _ := startTestSend(t, 16<<20)
	d1 := filepath.Join(t.TempDir(), "dir1")
	d2 := filepath.Join(t.TempDir(), "dir2")
	for _, d := range []string{d1, d2} {
		r := filepath.Join(d, "同名")
		if err := os.MkdirAll(r, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r, "x.txt"), []byte(d), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv.EnqueuePaths([]string{filepath.Join(d1, "同名"), filepath.Join(d2, "同名")})
	snap := srv.Snapshot()
	if len(snap.Items) != 2 || snap.Items[0].Name != "同名.zip" || snap.Items[1].Name != "同名(1).zip" {
		t.Fatalf("collision names=%+v", snap.Items)
	}
	phoneDir := t.TempDir()
	preexisting := []byte("do not overwrite")
	if err := os.WriteFile(filepath.Join(phoneDir, "同名.zip"), preexisting, 0600); err != nil {
		t.Fatal(err)
	}
	c := dialTest(t, srv)
	r := newSimReceiver(t, c, phoneDir)
	r.collect(t, 40*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 2 && allFinal(sn.Items) })
	if r.receipts[0].name != "同名(1).zip" {
		t.Fatalf("phone did not avoid pre-existing same name: %+v", r.receipts)
	}
	if b, err := os.ReadFile(filepath.Join(phoneDir, "同名.zip")); err != nil || string(b) != string(preexisting) {
		t.Fatalf("pre-existing phone file changed: %q %v", b, err)
	}
}

func TestFolderPackFailureAndCancelCleanStaging(t *testing.T) {
	staging := t.TempDir()
	if err := os.WriteFile(filepath.Join(staging, "stale.bin"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	srv, err := Start(Config{Port: 0, Host: "192.168.1.50", PCName: "small max", MaxFileBytes: 1024, StagingDir: staging, Token: "send-folder-small-max-token-1234"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if _, err := os.Stat(filepath.Join(staging, "stale.bin")); !os.IsNotExist(err) {
		t.Fatalf("stale staging survived startup: %v", err)
	}
	root := filepath.Join(t.TempDir(), "too-big")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	oversize := make([]byte, 64<<10)
	for i := range oversize {
		oversize[i] = byte((i*97 + i/5 + 3) % 251)
	}
	if err := os.WriteFile(filepath.Join(root, "x.bin"), oversize, 0600); err != nil {
		t.Fatal(err)
	}
	srv.EnqueuePaths([]string{root})
	us := waitSnap(t, srv, 20*time.Second, func(sn Snapshot) bool {
		return len(sn.Items) == 1 && sn.Items[0].State == "failed"
	})
	if us.Items[0].State != "failed" || us.Items[0].ErrorCode != "FILE_TOO_LARGE" {
		t.Fatalf("oversize folder result=%+v", us.Items[0])
	}
	if names, err := os.ReadDir(staging); err != nil || len(names) != 0 {
		t.Fatalf("partial ZIP after failure=%v err=%v", names, err)
	}

	cancelRoot := filepath.Join(t.TempDir(), "cancel-big")
	if err := os.MkdirAll(cancelRoot, 0700); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, 32<<20)
	for i := range big {
		big[i] = byte((i*59 + i/13) % 251)
	}
	if err := os.WriteFile(filepath.Join(cancelRoot, "big.bin"), big, 0600); err != nil {
		t.Fatal(err)
	}
	bigSrv, _ := startTestSend(t, 64<<20)
	bigSrv.EnqueuePaths([]string{cancelRoot})
	id := ""
	deadline := time.Now().Add(10 * time.Second)
	for {
		sn := bigSrv.Snapshot()
		if len(sn.Items) == 1 && sn.Items[0].State == "packing" {
			id = sn.Items[0].ID
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("packing state not observed: %+v", sn)
		}
		time.Sleep(2 * time.Millisecond)
	}
	bigSrv.Cancel(id)
	cs := waitSnap(t, bigSrv, 20*time.Second, func(sn Snapshot) bool { return len(sn.Items) == 1 && sn.Items[0].State == "canceled" })
	if cs.Items[0].ErrorCode != "CANCELED" {
		t.Fatalf("canceled=%+v", cs.Items[0])
	}
	if names, err := os.ReadDir(bigSrv.StagingDir()); err != nil || len(names) != 0 {
		t.Fatalf("partial ZIP after cancel=%v err=%v", names, err)
	}
}

var _ = strings.Contains

func TestFolderSendFailureCleansZipRetryRepacksAndSucceeds(t *testing.T) {
	srv, _ := startTestSend(t, 8<<20)
	root, small := makeFolderFixture(t, "retry-folder")
	srv.EnqueuePaths([]string{root})
	ready := waitSnap(t, srv, 10*time.Second, func(sn Snapshot) bool {
		return len(sn.Items) == 1 && sn.Items[0].State == "queued" && sn.Items[0].ArchiveProgress == 100
	})
	oldArchive := ready.Items[0].archivePath
	id := ready.Items[0].ID
	c := dialTest(t, srv)
	r := newSimReceiver(t, c, t.TempDir())
	r.forceMismatch = true
	r.collect(t, 20*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 1 && sn.Items[0].State == "failed" })
	if _, err := os.Stat(oldArchive); !os.IsNotExist(err) {
		t.Fatalf("temporary ZIP survived failed send: %v", err)
	}
	if names, err := os.ReadDir(srv.StagingDir()); err != nil || len(names) != 0 {
		t.Fatalf("staging after failed send=%v err=%v", names, err)
	}
	r.forceMismatch = false
	srv.Retry(id)
	r.collect(t, 30*time.Second, func() bool { sn := srv.Snapshot(); return len(sn.Items) == 1 && sn.Items[0].State == "done" })
	snap := srv.Snapshot()
	if len(r.receipts) != 1 || snap.Items[0].SavedName != "retry-folder.zip" {
		t.Fatalf("retry receipts=%+v item=%+v", r.receipts, snap.Items[0])
	}
	entries, err := zipEntries(t, r.receipts[len(r.receipts)-1].path)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range small {
		if entries["retry-folder/"+k] != v {
			t.Fatalf("retry ZIP entry %q mismatch", k)
		}
	}
	if names, err := os.ReadDir(srv.StagingDir()); err != nil || len(names) != 0 {
		t.Fatalf("staging after retry success=%v err=%v", names, err)
	}
}
