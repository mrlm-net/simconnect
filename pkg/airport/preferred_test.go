package airport

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestPreferredFromData: an end the data marks preferred (primaryPreferred /
// secondaryPreferred, the AIP's preferred QFU: TFFJ AD 2.22.1.3, 10) is
// the airport's PreferredRunways where KnownLimits has none; the table wins
// where it has them (LKPR 24, 06), and nothing marked gives none.
func TestPreferredFromData(t *testing.T) {
	var r RawRunway
	if err := json.Unmarshal([]byte(`{"primaryPreferred":true,"secondaryPreferred":true}`), &r); err != nil {
		t.Fatal(err)
	}
	if !r.PrimaryPreferred || !r.SecondaryPreferred {
		t.Fatalf("read %+v", r)
	}
	raw := rawLKPR(t)
	raw.ICAO = "XPRF" // not in KnownLimits
	l, err := BuildLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := LimitsFor(l, nil).PreferredRunways; len(got) != 0 {
		t.Errorf("none marked: preferred %v, want none", got)
	}
	raw.Runways[0].SecondaryPreferred = true
	l, err = BuildLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := l.Runways[0].Secondary.Name
	if !l.Runways[0].Secondary.Preferred || l.Runways[0].Primary.Preferred {
		t.Fatalf("runway %s: primary %v secondary %v", l.Runways[0].Name(), l.Runways[0].Primary.Preferred, l.Runways[0].Secondary.Preferred)
	}
	if got := LimitsFor(l, nil).PreferredRunways; !slices.Equal(got, []string{want}) {
		t.Errorf("%s marked: preferred %v, want [%s]", want, got, want)
	}
	raw.ICAO = "LKPR"
	l, err = BuildLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := LimitsFor(l, nil).PreferredRunways; !slices.Equal(got, []string{"24", "06"}) {
		t.Errorf("LKPR with %s marked: preferred %v, want the table's [24 06]", want, got)
	}
}
