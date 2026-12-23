package repair

import (
	"encoding/binary"
	"testing"
)

func TestParseDurationStringValue(t *testing.T) {
	cases := []struct {
		input    string
		want     float64
		wantSelf bool
	}{
		{input: "4200.5", want: 4200.5, wantSelf: true},
		{input: "01:42:00.000", want: 6120, wantSelf: true},
		{input: "N/A", wantSelf: false},
		{input: "", wantSelf: false},
		{input: "0", wantSelf: false},
		{input: "-1", wantSelf: false},
		{input: "bad", wantSelf: false},
	}
	for _, tc := range cases {
		got, ok := parseDurationStringValue(tc.input)
		if ok != tc.wantSelf {
			t.Fatalf("parseDurationStringValue(%q) ok = %v, want %v", tc.input, ok, tc.wantSelf)
		}
		if !tc.wantSelf {
			continue
		}
		if got < tc.want-0.001 || got > tc.want+0.001 {
			t.Fatalf("parseDurationStringValue(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}
}

func buildTestMPLS(clip string, inTicks, outTicks uint32) []byte {
	item := make([]byte, 64)
	copy(item[0:5], clip)
	copy(item[5:9], "M2TS")
	binary.BigEndian.PutUint32(item[12:16], inTicks)
	binary.BigEndian.PutUint32(item[16:20], outTicks)
	playlist := make([]byte, 10+2+len(item))
	binary.BigEndian.PutUint32(playlist[0:4], uint32(10+2+len(item)))
	binary.BigEndian.PutUint16(playlist[6:8], 1)
	binary.BigEndian.PutUint16(playlist[10:12], uint16(len(item)))
	copy(playlist[12:], item)
	data := make([]byte, 20+len(playlist))
	copy(data[0:4], "MPLS")
	copy(data[4:8], "0300")
	binary.BigEndian.PutUint32(data[8:12], 20)
	copy(data[20:], playlist)
	return data
}

func TestParseMplsDuration(t *testing.T) {
	data := buildTestMPLS("00001", 27000000, 27000000+45000*600)
	duration, clips, ok := parseMplsDuration(data)
	if !ok || duration < 599.9 || duration > 600.1 {
		t.Fatalf("duration = %v ok=%v, want 600", duration, ok)
	}
	if !clips["00001"] {
		t.Fatalf("clips missing 00001: %v", clips)
	}
	if _, _, bad := parseMplsDuration([]byte("not-mpls")); bad {
		t.Fatalf("invalid data must not parse")
	}
}
