package lsml

import (
	"strings"
	"testing"
)

// D-9 / LSML §3 rule 5 (gel LSDP/2.0, #41): the 13 cases of
// conformance/v1/fixtures/number-canon.json in lumencast-protocol.
// HashRaw canonicalises each submitted `input` literal to `canonical`.
// Merge awaits Mathias's D-9 confirmation (explicit precision loss).
func TestHashRaw_NumberCanonRule5(t *testing.T) {
	cases := [][2]string{
		{"1234567890123456789", "1234567890123456800"},
		{"2.0", "2"},
		{"1e-7", "1e-7"},
		{"1e-6", "0.000001"},
		{"1e20", "100000000000000000000"},
		{"1e21", "1e+21"},
		{"5e-324", "5e-324"},
		{"1.7976931348623157e308", "1.7976931348623157e+308"},
		{"9007199254740993", "9007199254740992"},
		{"-0", "0"},
		{"0.25", "0.25"},
		{"1920", "1920"},
		{"0.30000000000000004", "0.30000000000000004"},
	}
	for _, tc := range cases {
		input, canonical := tc[0], tc[1]
		_, canon, err := HashRaw([]byte(`{"v":` + input + `}`))
		if err != nil {
			t.Fatalf("HashRaw(%s): %v", input, err)
		}
		want := `"v":` + canonical
		if !strings.Contains(string(canon), want) {
			t.Errorf("HashRaw(%s) = %s, want canonical %s", input, canon, want)
		}
	}
}
