package helper

import (
	"fmt"
	"os"
	"strings"
)

// Listening reports whether some program here takes connections on a port.
func Listening(port int) bool {
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, _ := os.ReadFile(f)
		if listening(string(b), port) {
			return true
		}
	}
	return false
}

func listening(table string, port int) bool {
	want := fmt.Sprintf(":%04X", port)
	for _, l := range strings.Split(table, "\n") {
		// "0: 00000000:0016 00000000:0000 0A ...", where 0A means listening
		if f := strings.Fields(l); len(f) > 3 && f[3] == "0A" && strings.HasSuffix(f[1], want) {
			return true
		}
	}
	return false
}
