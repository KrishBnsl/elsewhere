package app

import (
	"slices"
	"testing"
)

func TestSamplesSkipTheIntro(t *testing.T) {
	var starts []int
	wav := sampleWindow(func(start int) []byte {
		starts = append(starts, start)
		return make([]byte, 45*sampleRate*2)
	})
	if !slices.Equal(starts, []int{20}) || len(wav) == 0 {
		t.Fatalf("want one decode from 20 s, got %v", starts)
	}
}

func TestShortSamplesStartAtTheBeginning(t *testing.T) {
	var starts []int
	wav := sampleWindow(func(start int) []byte {
		starts = append(starts, start)
		if start == 20 {
			return make([]byte, 2*sampleRate*2) // the sample ends a couple of seconds in
		}
		return make([]byte, 30*sampleRate*2)
	})
	if !slices.Equal(starts, []int{20, 0}) || len(wav) != 30*sampleRate*2 {
		t.Fatalf("want 20 then 0, got %v (%d bytes)", starts, len(wav))
	}
}

func TestDecodingSeeksPastTheIntro(t *testing.T) {
	args := decodeArgs(20)
	i, ss := slices.Index(args, "-i"), slices.Index(args, "-ss")
	if ss < 0 || args[ss+1] != "20" || ss < i {
		t.Fatalf("seek 20 s after the input: %q", args)
	}
	if r := slices.Index(args, "-ar"); r < 0 || args[r+1] != "48000" {
		t.Fatalf("CLAP needs 48 kHz audio: %q", args)
	}
	if slices.Contains(decodeArgs(0), "-ss") {
		t.Fatal("no seek from the start")
	}
}
