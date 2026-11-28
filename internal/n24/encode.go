package n24

import (
	"fmt"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// Encode applies the field obfuscation CheckSub2.php expects (the server
// ignores plain values). Byte i (1-based) of the windows-1250 text becomes
// two uppercase hex digits of b XOR (i*i + 0x7F), each pair prepended, so
// the result lists the bytes in reverse order.
func Encode(s string) string {
	b, err := charmap.Windows1250.NewEncoder().String(s)
	if err != nil {
		// Characters outside cp1250 (rare in file names): keep what encodes.
		b = encodeLossy(s)
	}
	var sb strings.Builder
	sb.Grow(2 * len(b))
	for i := len(b); i >= 1; i-- {
		fmt.Fprintf(&sb, "%02X", b[i-1]^byte(i*i+0x7F))
	}
	return sb.String()
}

// Decode reverses Encode.
func Decode(h string) (string, error) {
	n := len(h) / 2
	if len(h)%2 != 0 {
		return "", fmt.Errorf("odd length")
	}
	raw := make([]byte, n)
	for k := 0; k < n; k++ {
		var v byte
		if _, err := fmt.Sscanf(h[2*k:2*k+2], "%02X", &v); err != nil {
			return "", err
		}
		i := n - k // pairs are in reverse order
		raw[i-1] = v ^ byte(i*i+0x7F)
	}
	return charmap.Windows1250.NewDecoder().String(string(raw))
}

func encodeLossy(s string) string {
	enc := charmap.Windows1250.NewEncoder()
	var sb strings.Builder
	for _, r := range s {
		if b, err := enc.String(string(r)); err == nil {
			sb.WriteString(b)
		} else {
			sb.WriteByte('?')
		}
	}
	return sb.String()
}
