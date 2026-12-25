package gadget

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"keyhole/internal/config"
)

// A drive can only be used from one side at a time: neither a computer nor
// Keyhole expects files to change underneath it. So the owner hands it over.

func (p *Port) driveFile() string  { return filepath.Join(p.Data, "usb-drive.img") }
func (p *Port) mountPoint() string { return filepath.Join(p.Files, MountName) }

// medium is what is in the drive.
type medium struct {
	path string // empty for nothing
	ro   bool
	cd   bool
}

func (p *Port) medium(c config.USB) medium {
	switch c.Drive {
	case "drive":
		if _, err := os.Stat(p.driveFile()); err == nil && !c.Here {
			return medium{path: p.driveFile()}
		}
	case "image":
		path, err := p.image(c.Image)
		if err != nil {
			p.note = err.Error()
			return medium{ro: true}
		}
		return medium{path: path, ro: true, cd: needsCD(path)}
	}
	return medium{}
}

// image finds a disk image among the owner's files.
func (p *Port) image(name string) (string, error) {
	path, err := filepath.EvalSymlinks(filepath.Join(p.Files, filepath.Clean("/"+name)))
	if err == nil && !strings.HasPrefix(path, p.Files+"/") {
		err = fs.ErrNotExist
	}
	var st os.FileInfo
	if err == nil {
		st, err = os.Stat(path)
	}
	if err != nil {
		return "", config.ErrInvalid(fmt.Sprintf("The disk image %s isn't in Files any more.", filepath.Base(name)))
	}
	if !st.Mode().IsRegular() || st.Size() < 4096 {
		return "", config.ErrInvalid("That file isn't a disk image.")
	}
	return path, nil
}

// needsCD reports whether an image only makes sense as a CD. Most Linux .iso
// files can also be used as a USB stick, which has fewer limits.
func needsCD(path string) bool {
	if !strings.EqualFold(filepath.Ext(path), ".iso") {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [2]byte
	_, err = f.ReadAt(b[:], 510)
	return err != nil || b != [2]byte{0x55, 0xaa}
}

// insert changes what is in the drive. The computer sees a stick being
// pulled out and another put in.
func insert(m medium) error {
	lun := base + "/functions/" + storage + "/lun.0/"
	if read(lun+"file") == m.path && (m.path == "" || read(lun+"ro") == flag(m.ro)) {
		return nil
	}
	if read(lun+"file") != "" {
		if err := os.WriteFile(lun+"file", []byte("\n"), 0o644); errors.Is(err, syscall.EBUSY) {
			// The computer is holding on to it.
			_ = os.WriteFile(lun+"forced_eject", []byte("1"), 0o644)
		}
	}
	if m.path == "" {
		return nil
	}
	_ = os.WriteFile(lun+"cdrom", []byte(flag(m.cd)), 0o644)
	if err := os.WriteFile(lun+"ro", []byte(flag(m.ro)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(lun+"file", []byte(m.path), 0o644)
}

func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func mounted(dir string) bool {
	b, _ := os.ReadFile("/proc/mounts")
	return strings.Contains(string(b), " "+strings.ReplaceAll(dir, " ", `\040`)+" ")
}

// mount opens the drive in Files while Keyhole has it, and closes it when not.
func (p *Port) mount(c config.USB, m medium) {
	dir := p.mountPoint()
	want := c.Drive == "drive" && c.Here && m.path == ""
	if _, err := os.Stat(p.driveFile()); err != nil {
		want = false
	}
	on := mounted(dir)
	switch {
	case want && !on:
		if err := os.Mkdir(dir, 0o755); err != nil && !os.IsExist(err) {
			p.fail("The drive couldn't be opened.", err)
			return
		}
		out, err := exec.Command("mount", "-t", "vfat", "-o", "loop,noatime,nosuid,nodev,uid=1000,gid=1000,umask=022,utf8=1", p.driveFile(), dir).CombinedOutput()
		if err != nil {
			os.Remove(dir)
			p.fail("The drive couldn't be opened. If the computer formatted it in its own way, only the computer can use it.", fmt.Errorf("%w: %s", err, out))
		}
	case !want && on:
		if err := unmount(dir); err != nil {
			p.fail("A program is still using files on the drive, so it can't be handed over.", err)
			return
		}
		os.Remove(dir)
	}
}

func unmount(dir string) error {
	out, err := exec.Command("umount", dir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

// HandOver takes the drive back from Keyhole before giving it to the computer,
// so it is never open on both sides.
func (p *Port) HandOver() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if dir := p.mountPoint(); mounted(dir) {
		if err := unmount(dir); err != nil {
			log.Printf("usb: %v", err)
			return config.ErrInvalid("A program is still using files on the drive, so it can't be handed over.")
		}
		os.Remove(dir)
	}
	return nil
}

// Create makes an empty drive of size bytes, replacing any other.
func (p *Port) Create(size int64) error {
	if size < 64<<20 {
		return config.ErrInvalid("Make it at least 64 MB.")
	}
	if err := p.Delete(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var st syscall.Statfs_t
	if err := syscall.Statfs(p.Data, &st); err == nil && int64(st.Bavail)*int64(st.Bsize) < size+reserve {
		return config.ErrInvalid("There isn't that much room on the SD card.")
	}
	tmp := p.driveFile() + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	// Claim all of the space now, so the card can't fill up behind its back.
	if err = syscall.Fallocate(int(f.Fd()), 0, 0, size); err != nil {
		err = f.Truncate(size)
	}
	f.Close()
	if err == nil {
		var out []byte
		if out, err = exec.Command("mkfs.vfat", "-n", "KEYHOLE", tmp).CombinedOutput(); err != nil {
			err = fmt.Errorf("mkfs.vfat: %w: %s", err, out)
		}
	}
	if err == nil {
		err = os.Rename(tmp, p.driveFile())
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Delete throws the drive and everything on it away.
func (p *Port) Delete() error {
	if err := p.HandOver(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.udc != "" {
		if lun := base + "/functions/" + storage + "/lun.0/file"; read(lun) == p.driveFile() {
			_ = insert(medium{})
		}
	}
	if err := os.Remove(p.driveFile()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
