package sys

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	sector    = 512
	alignment = 8192 // sectors; 4 MiB suits the way SD cards are built inside
)

// planStorage reads a card's partition table and works out a second partition
// covering everything after the first. total is the card's size in sectors.
func planStorage(mbr []byte, total uint64) (entry []byte, start, size uint32, err error) {
	if len(mbr) != sector || mbr[510] != 0x55 || mbr[511] != 0xaa {
		return nil, 0, 0, errors.New("the card has no partition table")
	}
	part := func(i int) []byte { return mbr[446+16*i : 462+16*i] }
	for i := 1; i < 4; i++ {
		if part(i)[4] != 0 {
			return nil, 0, 0, fmt.Errorf("the card already has a partition %d", i+1)
		}
	}
	first := part(0)
	end := uint64(binary.LittleEndian.Uint32(first[8:])) + uint64(binary.LittleEndian.Uint32(first[12:]))
	if first[4] == 0 || end <= alignment || end > total {
		return nil, 0, 0, errors.New("the boot partition doesn't look right")
	}
	from := (end + alignment - 1) / alignment * alignment
	to := min(total, 1<<32-1) / alignment * alignment
	if to < from+64<<20/sector {
		return nil, 0, 0, errors.New("there is no room left on the card")
	}
	entry = []byte{0, 0xfe, 0xff, 0xff, 0x83, 0xfe, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(entry[8:], uint32(from))
	binary.LittleEndian.PutUint32(entry[12:], uint32(to-from))
	return entry, uint32(from), uint32(to - from), nil
}

// AddStorage gives the rest of the card to a second partition, and tells the
// kernel about it without needing a restart.
func AddStorage(disk string) error {
	f, err := os.OpenFile(disk, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	bytes, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	mbr := make([]byte, sector)
	if _, err := f.ReadAt(mbr, 0); err != nil {
		return err
	}
	entry, start, size, err := planStorage(mbr, uint64(bytes)/sector)
	if err != nil {
		return err
	}
	copy(mbr[446+16:], entry)
	if _, err := f.WriteAt(mbr, 0); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if fi, err := f.Stat(); err == nil && fi.Mode().IsRegular() { // an image file, in tests
		return nil
	}
	return tellKernel(f, 2, int64(start)*sector, int64(size)*sector)
}

// tellKernel adds one partition to the kernel's list (BLKPG_ADD_PARTITION).
func tellKernel(f *os.File, number int32, start, length int64) error {
	type partition struct {
		start, length int64
		number        int32
		names         [128]byte
	}
	type request struct {
		op, flags, size int32
		data            unsafe.Pointer
	}
	const blkpg, add = 0x1269, 1
	p := &partition{start: start, length: length, number: number}
	r := &request{op: add, size: int32(unsafe.Sizeof(*p)), data: unsafe.Pointer(p)}
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), blkpg, uintptr(unsafe.Pointer(r)))
	runtime.KeepAlive(p)
	if e != 0 {
		return e
	}
	return nil
}
