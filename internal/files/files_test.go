package files

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T) (*Store, string) {
	t.Helper()
	top := t.TempDir()
	os.WriteFile(filepath.Join(top, "secret"), []byte("owner hash"), 0o600)
	s, err := Open(filepath.Join(top, "files"), false)
	if err != nil {
		t.Fatal(err)
	}
	return s, filepath.Join(top, "files")
}

func save(t *testing.T, s *Store, p, body string) {
	t.Helper()
	if err := s.Save(p, strings.NewReader(body), int64(len(body)), false); err != nil {
		t.Fatal(p, err)
	}
}

func TestNoEscape(t *testing.T) {
	s, dir := setup(t)
	os.Symlink("../secret", filepath.Join(dir, "link"))
	os.Symlink("/etc", filepath.Join(dir, "etc"))
	os.Symlink("..", filepath.Join(dir, "up"))
	for _, p := range []string{"../secret", "a/../../secret", "/../secret", "link", "etc/passwd", "up/secret", "..", "\x00"} {
		if txt, err := s.Text(p); err == nil {
			t.Errorf("read %q: %q", p, txt)
		}
	}
	_ = s.Save("up/new", strings.NewReader("x"), 1, true)
	_ = s.Save("../new", strings.NewReader("x"), 1, true)
	_ = s.Move("link", "../moved")
	_ = s.Delete("up/secret")
	if l, _ := os.ReadDir(filepath.Dir(dir)); len(l) != 2 {
		t.Error("something changed outside the folder:", l)
	}
	// Deleting a link must not delete what it points to.
	if err := s.Delete("etc"); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat("/etc/passwd"); err != nil {
		t.Fatal("!!", err)
	}
}

func TestSaveAndList(t *testing.T) {
	s, dir := setup(t)
	save(t, s, "b.txt", "two")
	save(t, s, "deep/er/a.txt", "one")
	save(t, s, "B2", "")
	l, err := s.List("")
	if err != nil || len(l) != 3 || l[0].Name != "deep" || l[1].Name != "b.txt" || l[2].Name != "B2" {
		t.Fatalf("%+v %v", l, err)
	}
	if err := s.Save("b.txt", strings.NewReader("x"), 1, false); !errors.Is(err, fs.ErrExist) {
		t.Error("overwrote without asking:", err)
	}
	if err := s.Save("b.txt", strings.NewReader("half"), 100, true); err == nil {
		t.Error("kept an upload that was cut off")
	}
	if txt, _ := s.Text("b.txt"); txt != "two" {
		t.Errorf("a failed upload damaged the old file: %q", txt)
	}
	if l, _ := os.ReadDir(filepath.Join(dir, incoming)); len(l) != 0 {
		t.Error("left a partial upload behind")
	}
	if err := s.SetExec("b.txt", true); err != nil {
		t.Error(err)
	}
	if err := s.Save("b.txt", strings.NewReader("#!"), 2, true); err != nil {
		t.Error(err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "b.txt")); fi.Mode().Perm()&0o100 == 0 {
		t.Error("editing a script stopped it being runnable")
	}
}

func TestMoveDelete(t *testing.T) {
	s, _ := setup(t)
	save(t, s, "d/x", "1")
	save(t, s, "y", "2")
	for _, m := range [][2]string{{"y", "d"}, {"d", "d/e"}, {"", "z"}, {"gone", "z"}, {"y", incoming + "/q"}} {
		if s.Move(m[0], m[1]) == nil {
			t.Error("moved", m)
		}
	}
	if err := s.Move("d", "e"); err != nil {
		t.Error(err)
	}
	if s.Delete("") == nil || s.Delete("/") == nil || s.Delete("gone") == nil {
		t.Error("deleted something it shouldn't")
	}
	if err := s.Delete("e"); err != nil {
		t.Error(err)
	}
	if l, _ := s.List(""); len(l) != 1 {
		t.Error(l)
	}
}

func TestZip(t *testing.T) {
	s, dir := setup(t)
	save(t, s, "p/a", "aaa")
	save(t, s, "p/q/b", "bbb")
	os.Symlink("../../secret", filepath.Join(dir, "p", "l"))
	var b bytes.Buffer
	if err := s.Zip("p", &b); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, f := range z.File {
		r, _ := f.Open()
		c, _ := io.ReadAll(r)
		got += f.Name + "=" + string(c) + " "
	}
	if got != "a=aaa q/= q/b=bbb " {
		t.Errorf("%q", got)
	}
}

func TestTextLimits(t *testing.T) {
	s, _ := setup(t)
	save(t, s, "bin", "a\x00b")
	save(t, s, "big", strings.Repeat("a", maxText+1))
	for _, p := range []string{"bin", "big", ""} {
		if _, err := s.Text(p); err == nil {
			t.Error("opened", p)
		}
	}
}

func TestCopyAndSearch(t *testing.T) {
	s, err := Open(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	put := func(p string) {
		if err := s.Save(p, strings.NewReader("hello"), 5, false); err != nil {
			t.Fatal(err)
		}
	}
	put("a/Fern.TXT")
	put("a/b/fernando")
	put("other")
	s.SetExec("other", true)
	if err := s.Copy("other", "a/twin"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List("a"); len(l) != 3 || !l[2].Exec || l[2].Size != 5 {
		t.Errorf("%+v", l)
	}
	if s.Copy("other", "a/twin") == nil || s.Copy("a", "c") == nil || s.Copy("nope", "c") == nil {
		t.Error("copied what it shouldn't")
	}
	got, all, err := s.Search("", "fern")
	if err != nil || !all || len(got) != 2 || got[0].Path != "a/Fern.TXT" && got[1].Path != "a/Fern.TXT" {
		t.Errorf("%+v %v %v", got, all, err)
	}
	if got, _, _ := s.Search("a/b", "f"); len(got) != 1 {
		t.Errorf("%+v", got)
	}
}
