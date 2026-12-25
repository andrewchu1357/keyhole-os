// Khpack makes and checks Keyhole OS update files.
package main

import (
	"archive/tar"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"keyhole/internal/update"
)

func check(err error) {
	if err != nil {
		log.Fatalf("khpack: %v", err)
	}
}

func readKey(path string) ed25519.PrivateKey {
	b, err := os.ReadFile(path)
	check(err)
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	check(err)
	if len(seed) != ed25519.SeedSize {
		log.Fatal("khpack: not an update key")
	}
	return ed25519.NewKeyFromSeed(seed)
}

func main() {
	log.SetFlags(0)
	if len(os.Args) < 3 {
		log.Fatal("usage: khpack keygen|public <key>, or khpack pack -version V -key K -dir D -out F")
	}
	switch os.Args[1] {
	case "keygen":
		_, k, err := ed25519.GenerateKey(nil)
		check(err)
		f, err := os.OpenFile(os.Args[2], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // never replace a key
		check(err)
		_, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(k.Seed()))
		check(err)
		check(f.Close())
	case "public":
		fmt.Println(base64.StdEncoding.EncodeToString(readKey(os.Args[2]).Public().(ed25519.PublicKey)))
	case "pack":
		pack(os.Args[2:])
	default:
		log.Fatal("khpack: unknown command")
	}
}

func pack(args []string) {
	fl := flag.NewFlagSet("pack", flag.ExitOnError)
	version, key := fl.String("version", "", ""), fl.String("key", "", "")
	dir, out := fl.String("dir", "", ""), fl.String("out", "", "")
	check(fl.Parse(args))
	k := readKey(*key)
	m := update.Manifest{System: "keyhole", Version: *version, Built: time.Now().UTC().Format(time.RFC3339)}
	check(filepath.WalkDir(*dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(*dir, p)
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		n, err := io.Copy(h, f)
		m.Files = append(m.Files, update.File{Name: filepath.ToSlash(rel), Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
		return err
	}))
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Name < m.Files[j].Name })
	mb, err := json.Marshal(m)
	check(err)
	sig := ed25519.Sign(k, mb)
	// Check it the way a Keyhole will before letting it out of the door.
	_, err = update.Verify(mb, sig, base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)))
	check(err)

	f, err := os.Create(*out)
	check(err)
	t := tar.NewWriter(f)
	add := func(name string, size int64, r io.Reader) {
		check(t.WriteHeader(&tar.Header{Name: name, Size: size, Mode: 0o644, Format: tar.FormatUSTAR}))
		_, err := io.Copy(t, r)
		check(err)
	}
	add(update.ManifestName, int64(len(mb)), strings.NewReader(string(mb)))
	add(update.SignatureName, int64(len(sig)), strings.NewReader(string(sig)))
	for _, x := range m.Files {
		r, err := os.Open(filepath.Join(*dir, filepath.FromSlash(x.Name)))
		check(err)
		add(x.Name, x.Size, r)
		r.Close()
	}
	check(t.Close())
	check(f.Close())
}
