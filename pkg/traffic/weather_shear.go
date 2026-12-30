package traffic

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"strings"
	"time"
)

// Wind shear and gusts (weather operations, step 3). UK CAA CAP 493 S2 Ch4:
// low-level wind shear lies between the surface and about 1,500 ft
// (§1.2); a crew going around for it may climb above the missed
// approach's altitude (§4.2, §5.1); its report gives the warning, the
// height, the time and the effect (§5.3), and ATC relays it to the inbound
// and outbound aircraft after it until told it is gone (§5.2), on the ATIS
// too (§6.1). A tailwind is said with a question (S2 Ch1 §24.2). The
// numbers below not from it are estimates.
const (
	// WxShearReportFor: a report stands this long after the last one (no
	// crew confirms it gone): on the ATIS, relayed, and crews meeting it.
	WxShearReportFor = 20 * time.Minute
	// WxShearGustKts: in the simulator's weather (WxFromSim), gusts this
	// much above the mean wind give wind shear on the finals in use.
	WxShearGustKts = 15.0
	// WxShearOvershootFt: a wind-shear go-around climbs this much above the
	// missed approach's altitude (§4.2: maximum thrust), and the rejoin is
	// planned with it.
	WxShearOvershootFt = 1000.0
	// WxShearChangeAfter wind-shear go-arounds on one landing end within
	// WxShearChangeWithin move the arrivals to another end where one
	// suits.
	WxShearChangeAfter  = 2
	WxShearChangeWithin = 20 * time.Minute
	// WxShearReportAfter: the crew reports the shear this long after its
	// go-around call (§3.2: the workload first).
	WxShearReportAfter = 40 * time.Second
	// WxTailwindSaidKts: a tailwind component this strong or more, gusts
	// included, is said with its question (§24.2).
	WxTailwindSaidKts = 3.0
	// WxGustAddMaxKts: the most a gust adds to the approach speed
	// (WxGustAdd).
	WxGustAddMaxKts = 10.0
)

// WxShearGoAroundShare is the chance a crew on a final with wind shear goes
// around for it, by level, judged once an approach (estimates).
func WxShearGoAroundShare(level WxLevel) float64 {
	switch level {
	case WxFun:
		return 0.1
	case WxSimulation:
		return 0.4
	}
	return 0.25
}

// WxShearGoesAround tells whether cs's crew goes around for wind shear on
// its approach number n (from 0), the same for the same seed.
func WxShearGoesAround(seed uint64, cs string, n int, level WxLevel) bool {
	h := fnv.New64a()
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], seed)
	h.Write(b[:])
	h.Write([]byte(strings.ToUpper(cs)))
	binary.LittleEndian.PutUint64(b[:], uint64(n))
	h.Write(b[:])
	return float64(h.Sum64()>>11)/float64(1<<53) < WxShearGoAroundShare(level)
}

// WxGustAdd is what the gusts add to an approach speed: half the gust
// factor (gust above the mean wind), at most WxGustAddMaxKts, whole knots
// (estimate).
func WxGustAdd(windKts, gustKts float64) float64 {
	if gustKts <= windKts {
		return 0
	}
	return math.Min(math.Round((gustKts-windKts)/2), WxGustAddMaxKts)
}

// GenerateShear is the wind shear generated for airport icao (WxRandom),
// the same for the same seed: on the finals in use (Runway ""), ok false
// for none. Chances: fun none, standard 15%, simulation 30%; a loss of 10
// to 25 kt between 200 and 800 ft (estimates).
func GenerateShear(seed uint64, level WxLevel, icao string) (WxShear, bool) {
	h := fnv.New64a()
	h.Write([]byte("shear " + strings.ToUpper(icao)))
	r := rand.New(rand.NewPCG(seed, h.Sum64()))
	chance := 0.15
	switch level {
	case WxFun:
		chance = 0
	case WxSimulation:
		chance = 0.3
	}
	if r.Float64() >= chance {
		return WxShear{}, false
	}
	return WxShear{LossKts: float64(10 + r.IntN(4)*5), AtFt: float64(200 + r.IntN(7)*100)}, true
}

// ShearEffect is a shear's effect as said: "loss of 20 knots at 500 feet",
// "gain of 15 knots", "" none known.
func ShearEffect(s WxShear) string {
	if s.LossKts == 0 {
		if s.AtFt > 0 {
			return fmt.Sprintf("at %.0f feet", s.AtFt)
		}
		return ""
	}
	t := fmt.Sprintf("loss of %.0f knots", math.Abs(s.LossKts))
	if s.LossKts < 0 {
		t = fmt.Sprintf("gain of %.0f knots", math.Abs(s.LossKts))
	}
	if s.AtFt > 0 {
		t += fmt.Sprintf(" at %.0f feet", s.AtFt)
	}
	return t
}

// ShearWhere is where a shear is as said: "on final runway 24", "on
// climb-out runway 24".
func ShearWhere(s WxShear) string {
	if s.Departure {
		return "on climb-out runway " + s.Runway
	}
	return "on final runway " + s.Runway
}

// The wind shear's and the tailwind's intents.
const (
	// IntentWindShearReport: a crew's report (§5.3): "Ruzyne Tower, CSA1,
	// windshear on final runway 24 at 1432, loss of 20 knots at 500 feet".
	IntentWindShearReport Intent = "windshear_report"
	// IntentWindShearWarning: ATC relaying it (§5.2): "CSA1, windshear
	// warning, A320 reported windshear on final runway 24 at 1432, loss of
	// 20 knots at 500 feet".
	IntentWindShearWarning Intent = "windshear_warning"
	// IntentTailwind: "CSA1, tailwind 4 knots, report your intentions?"
	// (S2 Ch1 §24.2).
	IntentTailwind Intent = "tailwind"
	// IntentTailwindAccept: the crew's answer: "CSA1, we can accept runway
	// 06".
	IntentTailwindAccept Intent = "tailwind_accept"
)

// ParamShear: a shear's effect as said (ShearEffect); ParamTailwind: a
// tailwind component, knots.
const (
	ParamShear    = "shear"
	ParamTailwind = "tailwind"
)

// WindShearReport is a crew's wind-shear report to station (§5.3): the
// warning, where and when, and the effect.
func WindShearReport(pos Position, station, cs string, s WxShear) Transmission {
	t := cs + ", windshear " + ShearWhere(s)
	if station != "" {
		t = station + ", " + t
	}
	if !s.At.IsZero() {
		t += " at " + s.At.UTC().Format("1504")
	}
	if e := ShearEffect(s); e != "" {
		t += ", " + e
	}
	return pilotTx(pos, cs, IntentWindShearReport, map[string]string{ParamRunway: s.Runway, ParamShear: ShearEffect(s)}, t)
}

// WindShearWarning is ATC relaying a report to cs (§5.2): "CSA1, windshear
// warning, A320 reported windshear on final runway 24 at 1432, loss of 20
// knots at 500 feet"; one not reported by an aircraft "windshear
// reported".
func WindShearWarning(pos Position, cs string, s WxShear) Transmission {
	by := "windshear reported"
	if s.Type != "" {
		by = s.Type + " reported windshear"
	}
	t := cs + ", windshear warning, " + by + " " + ShearWhere(s)
	if !s.At.IsZero() {
		t += " at " + s.At.UTC().Format("1504")
	}
	if e := ShearEffect(s); e != "" {
		t += ", " + e
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentWindShearWarning, Text: t,
		Params: map[string]string{ParamRunway: s.Runway, ParamShear: ShearEffect(s), ParamWeather: "1"}}
}

// TailwindIntentions tells cs of the tailwind on its runway and asks its
// intentions (S2 Ch1 §24.2): "CSA1, tailwind 4 knots, report your
// intentions?"; with none known "CSA1, caution tailwind, report your
// intentions?".
func TailwindIntentions(pos Position, cs string, kts float64) Transmission {
	t := cs + ", caution tailwind, report your intentions?"
	if kts > 0 {
		t = fmt.Sprintf("%s, tailwind %.0f knots, report your intentions?", cs, math.Round(kts))
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentTailwind, Text: t,
		Params: map[string]string{ParamTailwind: fmt.Sprintf("%.0f", math.Round(kts)), ParamWeather: "1"}}
}

// TailwindAccept is the crew taking its runway with the tailwind: "CSA1, we
// can accept runway 06".
func TailwindAccept(pos Position, cs, runway string) Transmission {
	return pilotTx(pos, cs, IntentTailwindAccept, map[string]string{ParamRunway: runway}, cs+", we can accept runway "+runway)
}
