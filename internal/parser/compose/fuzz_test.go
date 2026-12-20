package compose

import "testing"

func FuzzPortBinding(f *testing.F) {
	for _, input := range []string{"80", "127.0.0.1:8080:80", "[::1]:8053:53/udp", "1-65535", "65536", "80/bad"} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 1024 {
			return
		}
		target, published, protocol, ok := parsePortDetails(input)
		if !ok {
			return
		}
		if target < 1 || target > 65535 || published < 1 || published > 65535 {
			t.Fatal("invalid port range accepted")
		}
		if protocol != "TCP" && protocol != "UDP" && protocol != "SCTP" {
			t.Fatal("invalid protocol accepted")
		}
	})
}
