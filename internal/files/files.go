// Package files is the owner's storage. Everything goes through os.Root, so
// no path, link or trick can reach outside the files folder.
package files

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"keyhole/internal/config"
)

const (
	incoming = ".incoming" // half-finished uploads
	reserve  = 24 << 20    // space kept free so the system can always save settings
	maxText  = 512 << 10   // largest file the page's editor opens
	uid, gid = 1000, 1000
)

// Store is the files folder.
type Store struct {
	root  *os.Root
	dir   string
	chown bool
}

// Entry is one file or folder.
type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Link bool   `json:"link,omitempty"`
	Exec bool   `json:"exec,omitempty"`
	Size int64  `json:"size"`
	Mod  int64  `json:"mod"`
}

// Open prepares dir. chown gives new files to the ordinary account that
// programs run as.
func Open(dir string, chown bool) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if chown {
		_ = os.Chown(dir, uid, gid)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	_ = r.RemoveAll(incoming)
	return &Store{root: r, dir: dir, chown: chown}, nil
}

func clean(p string) (string, error) {
	if !utf8.ValidString(p) || strings.ContainsRune(p, 0) || len(p) > 4096 {
		return "", config.ErrInvalid("That name can't be used.")
	}
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	if p == "" {
		return ".", nil
	}
	if p == incoming || strings.HasPrefix(p, incoming+"/") {
		return "", config.ErrInvalid("That name is reserved.")
	}
	for _, part := range strings.Split(p, "/") {
		if len(part) > 255 {
			return "", config.ErrInvalid("That name is too long.")
		}
	}
	return p, nil
}

// friendly turns system errors into something worth reading.
func friendly(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return config.ErrInvalid("That file or folder isn't there any more.")
	case errors.Is(err, fs.ErrExist):
		return config.ErrInvalid("Something with that name already exists.")
	case errors.Is(err, syscall.ENOSPC):
		return config.ErrInvalid("The SD card is full.")
	case errors.Is(err, syscall.EROFS):
		return config.ErrInvalid("The SD card has become read-only. It may be failing.")
	case errors.Is(err, syscall.ENOTDIR):
		return config.ErrInvalid("That isn't a folder.")
	case errors.Is(err, syscall.EISDIR):
		return config.ErrInvalid("That is a folder.")
	}
	return err
}

func (s *Store) own(p string) {
	if s.chown {
		_ = s.root.Lchown(p, uid, gid)
	}
}

// List returns a folder's contents, folders first.
func (s *Store) List(p string) ([]Entry, error) {
	p, err := clean(p)
	if err != nil {
		return nil, err
	}
	d, err := s.root.Open(p)
	if err != nil {
		return nil, friendly(err)
	}
	defer d.Close()
	items, err := d.ReadDir(-1)
	if err != nil {
		return nil, friendly(err)
	}
	out := make([]Entry, 0, len(items))
	for _, it := range items {
		if p == "." && it.Name() == incoming {
			continue
		}
		fi, err := it.Info()
		if err != nil {
			continue
		}
		e := Entry{Name: it.Name(), Dir: fi.IsDir(), Mod: fi.ModTime().Unix()}
		if fi.Mode()&fs.ModeSymlink != 0 {
			e.Link = true
			if t, err := s.root.Stat(path.Join(p, it.Name())); err == nil {
				fi = t
				e.Dir = t.IsDir()
			}
		}
		if !e.Dir {
			e.Size, e.Exec = fi.Size(), fi.Mode()&0o100 != 0
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Mkdir makes a folder.
func (s *Store) Mkdir(p string) error {
	p, err := clean(p)
	if err != nil {
		return err
	}
	if err := s.root.Mkdir(p, 0o755); err != nil {
		return friendly(err)
	}
	s.own(p)
	return nil
}

// Move renames or moves something. It never overwrites.
func (s *Store) Move(from, to string) error {
	from, err := clean(from)
	if err != nil {
		return err
	}
	if to, err = clean(to); err != nil {
		return err
	}
	if from == "." || to == "." {
		return config.ErrInvalid("The main folder can't be moved.")
	}
	if to == from {
		return nil
	}
	if strings.HasPrefix(to, from+"/") {
		return config.ErrInvalid("A folder can't be moved into itself.")
	}
	if _, err := s.root.Lstat(to); err == nil {
		return config.ErrInvalid("Something with that name already exists.")
	}
	return friendly(s.root.Rename(from, to))
}

// Delete removes a file, or a folder and everything in it.
func (s *Store) Delete(p string) error {
	p, err := clean(p)
	if err != nil {
		return err
	}
	if p == "." {
		return config.ErrInvalid("The main folder can't be deleted.")
	}
	if _, err := s.root.Lstat(p); err != nil {
		return friendly(err)
	}
	return friendly(s.root.RemoveAll(p))
}

// Copy duplicates a file.
func (s *Store) Copy(from, to string) error {
	f, fi, err := s.OpenFile(from)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi.IsDir() {
		return config.ErrInvalid("Only files can be copied, not whole folders.")
	}
	if err := s.Save(to, f, fi.Size(), false); errors.Is(err, fs.ErrExist) {
		return config.ErrInvalid("Something with that name already exists.")
	} else if err != nil {
		return err
	}
	return s.SetExec(to, fi.Mode()&0o100 != 0)
}

// Found is a search result.
type Found struct {
	Path string `json:"path"`
	Entry
}

// Search looks for names containing q, everywhere under p. It gives up after a
// while: a slow card can hold a lot of files.
func (s *Store) Search(p, q string) (out []Found, all bool, err error) {
	if p, err = clean(p); err != nil {
		return nil, false, err
	}
	q = strings.ToLower(q)
	out, all = []Found{}, true
	limit := time.Now().Add(4 * time.Second)
	err = fs.WalkDir(s.root.FS(), p, func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == p {
			return nil
		}
		if name == incoming {
			return fs.SkipDir
		}
		if len(out) >= 200 || time.Now().After(limit) {
			all = false
			return fs.SkipAll
		}
		if !strings.Contains(strings.ToLower(d.Name()), q) {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			e := Entry{Name: d.Name(), Dir: d.IsDir(), Mod: fi.ModTime().Unix()}
			if !e.Dir {
				e.Size, e.Exec = fi.Size(), fi.Mode()&0o100 != 0
			}
			out = append(out, Found{name, e})
		}
		return nil
	})
	return out, all, friendly(err)
}

// SetExec marks a file as a runnable program, or not.
func (s *Store) SetExec(p string, on bool) error {
	p, err := clean(p)
	if err != nil {
		return err
	}
	mode := fs.FileMode(0o644)
	if on {
		mode = 0o755
	}
	fi, err := s.root.Stat(p)
	if err != nil {
		return friendly(err)
	}
	if !fi.Mode().IsRegular() {
		return config.ErrInvalid("Only files can be made runnable.")
	}
	return friendly(s.root.Chmod(p, mode))
}

func (s *Store) free() uint64 {
	var st syscall.Statfs_t
	if syscall.Statfs(s.dir, &st) != nil {
		return 0
	}
	return st.Bavail * uint64(st.Bsize)
}

// Save stores r at p. The file appears only once it is complete. size is the
// expected length, or -1.
func (s *Store) Save(p string, r io.Reader, size int64, replace bool) error {
	p, err := clean(p)
	if err != nil {
		return err
	}
	if p == "." {
		return config.ErrInvalid("Give the file a name.")
	}
	mode := fs.FileMode(0o644)
	if fi, err := s.root.Stat(p); err == nil {
		if fi.IsDir() {
			return config.ErrInvalid("There is already a folder with that name.")
		}
		if !replace {
			return fs.ErrExist
		}
		mode = fi.Mode().Perm()
	}
	room := int64(s.free()) - reserve
	if size > room || room <= 0 {
		return config.ErrInvalid("There isn't enough space on the SD card.")
	}
	if err := s.root.MkdirAll(incoming, 0o700); err != nil {
		return friendly(err)
	}
	id := make([]byte, 8)
	rand.Read(id)
	tmp := incoming + "/" + hex.EncodeToString(id)
	f, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return friendly(err)
	}
	n, err := io.CopyBuffer(struct{ io.Writer }{f}, io.LimitReader(r, room+1), make([]byte, 128<<10))
	switch {
	case err != nil:
	case n > room:
		err = config.ErrInvalid("There isn't enough space on the SD card.")
	case size >= 0 && n != size:
		err = io.ErrUnexpectedEOF
	default:
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		s.own(tmp)
		_ = s.root.Chmod(tmp, mode)
		if dir := path.Dir(p); dir != "." {
			if _, serr := s.root.Stat(dir); serr != nil { // dropping a folder makes its subfolders as it goes
				err = s.mkdirs(dir)
			}
		}
	}
	if err == nil {
		err = s.root.Rename(tmp, p)
	}
	if err != nil {
		_ = s.root.Remove(tmp)
		return friendly(err)
	}
	return nil
}

func (s *Store) mkdirs(p string) error {
	at := ""
	for _, part := range strings.Split(p, "/") {
		at = path.Join(at, part)
		if err := s.root.Mkdir(at, 0o755); err == nil {
			s.own(at)
		} else if !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// OpenFile opens a file for downloading.
func (s *Store) OpenFile(p string) (*os.File, fs.FileInfo, error) {
	p, err := clean(p)
	if err != nil {
		return nil, nil, err
	}
	fi, err := s.root.Stat(p)
	if err != nil {
		return nil, nil, friendly(err)
	}
	if !fi.Mode().IsRegular() && !fi.IsDir() { // opening a pipe would hang
		return nil, nil, config.ErrInvalid("That isn't an ordinary file.")
	}
	f, err := s.root.Open(p)
	if err != nil {
		return nil, nil, friendly(err)
	}
	return f, fi, nil
}

// Text returns a file's contents for editing.
func (s *Store) Text(p string) (string, error) {
	f, fi, err := s.OpenFile(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi.IsDir() {
		return "", config.ErrInvalid("That is a folder.")
	}
	if fi.Size() > maxText {
		return "", config.ErrInvalid("That file is too big to edit here. Download it instead.")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxText))
	if err != nil {
		return "", friendly(err)
	}
	if !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return "", config.ErrInvalid("That isn't a text file, so it can't be edited here. Download it instead.")
	}
	return string(b), nil
}

// Zip streams a folder as a zip file. Nothing is compressed: a Pi Zero sends
// data faster than it can squeeze it.
func (s *Store) Zip(p string, w io.Writer) error {
	p, err := clean(p)
	if err != nil {
		return err
	}
	z := zip.NewWriter(w)
	err = fs.WalkDir(s.root.FS(), p, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip what can't be read and carry on
		}
		if p == "." && name == incoming {
			return fs.SkipDir
		}
		rel := name
		if p != "." {
			rel = strings.TrimPrefix(strings.TrimPrefix(name, p), "/")
		}
		if rel == "" || rel == "." {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		h := &zip.FileHeader{Name: rel, Method: zip.Store, Modified: fi.ModTime().UTC().Truncate(time.Second)}
		h.SetMode(fi.Mode())
		if d.IsDir() {
			h.Name += "/"
			_, err = z.CreateHeader(h)
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		f, err := s.root.Open(name)
		if err != nil {
			return nil
		}
		defer f.Close()
		out, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, f)
		return err
	})
	if err != nil {
		return err
	}
	return z.Close()
}
