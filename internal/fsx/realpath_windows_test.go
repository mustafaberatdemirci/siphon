package fsx

import "testing"

func TestTrimFinalPathPrefix(t *testing.T) {
	for in, want := range map[string]string{
		`\\?\C:\Users\x`:       `C:\Users\x`,
		`\\?\UNC\nas\share\dl`: `\\nas\share\dl`,
		`C:\already\plain`:     `C:\already\plain`,
	} {
		if got := trimFinalPathPrefix(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
