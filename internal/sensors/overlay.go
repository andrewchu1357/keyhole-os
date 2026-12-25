package sensors

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The Pi's pins can be switched to other jobs while it is running, by adding
// a piece to the kernel's description of the hardware. That saves a restart,
// and saves the owner from editing config.txt.
const overlays = "/sys/kernel/config/device-tree/overlays"

func quiet(name string, args ...string) { _ = exec.Command(name, args...).Run() }

func addOverlay(name, file string) error {
	if _, err := os.Stat("/sys/kernel/config/device-tree"); err != nil {
		quiet("mount", "-t", "configfs", "none", "/sys/kernel/config")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	dir := filepath.Join(overlays, "keyhole-"+name)
	if err := os.Mkdir(dir, 0o755); err != nil && !os.IsExist(err) {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "dtbo"), b, 0o644); err != nil {
		os.Remove(dir)
		return fmt.Errorf("the kernel refused %s: %w", name, err)
	}
	if s, _ := os.ReadFile(filepath.Join(dir, "status")); strings.TrimSpace(string(s)) != "applied" {
		os.Remove(dir)
		return fmt.Errorf("%s couldn't be added", name)
	}
	return nil
}

func hasOverlay(name string) bool {
	_, err := os.Stat(filepath.Join(overlays, "keyhole-"+name))
	return err == nil
}

func dropOverlay(name string) { os.Remove(filepath.Join(overlays, "keyhole-"+name)) }

func waitFor(path string) bool {
	for range 40 {
		if m, _ := filepath.Glob(path); len(m) > 0 {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}
