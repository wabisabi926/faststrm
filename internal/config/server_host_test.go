package config

import "testing"

// TestNormalizeServerHost_FnOSForcesIPv4 验证 fNOS 运行时不会绑定 IPv6 通配地址。
func TestNormalizeServerHost_FnOSForcesIPv4(t *testing.T) {
	t.Setenv("TRIM_APPNAME", "faststrm")

	cases := []struct {
		in   string
		want string
	}{
		{"", "0.0.0.0"},
		{"::", "0.0.0.0"},
		{"[::]", "0.0.0.0"},
		{"0.0.0.0", "0.0.0.0"},
		{"127.0.0.1", "127.0.0.1"},
	}
	for _, c := range cases {
		if got := normalizeServerHost(c.in); got != c.want {
			t.Errorf("normalizeServerHost(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestNormalizeServerHost_NonFnOSKeepsValue 验证非 fNOS 部署不受影响。
func TestNormalizeServerHost_NonFnOSKeepsValue(t *testing.T) {
	t.Setenv("TRIM_APPNAME", "")
	t.Setenv("TRIM_APPDEST", "")
	t.Setenv("TRIM_PKGVAR", "")

	for _, in := range []string{"", "::", "[::]", "0.0.0.0"} {
		if got := normalizeServerHost(in); got != in {
			t.Errorf("non-fNOS normalizeServerHost(%q) = %q, want unchanged", in, got)
		}
	}
}
