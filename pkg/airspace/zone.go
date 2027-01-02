package airspace

// The controlled zones a VFR flight's path meets (a zone transit): each
// class B, C or D record the path enters at its altitude, where it enters
// and leaves, its limits, and who works it when the caller knows the
// aerodrome inside it (station, frequency, visual reporting points). The
// records carry no station and, in every record dumped so far, no
// frequency (Airspace.Frequency), so those come from the caller's
// ZoneAirport; the record's own frequency is the fallback.

// ZonePoint is a visual reporting point of a zone.
type ZonePoint struct {
	Name string  `json:"name"` // as said: "NOVEMBER"
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	// Entry: an entry and exit point of the zone (else a route point
	// inside it).
	Entry bool `json:"entry,omitempty"`
}

// ZoneAirport is an aerodrome whose zone a path may meet, as the caller's
// data has it: a zone is the airport's when the airport's reference point
// lies inside the zone's outline.
type ZoneAirport struct {
	ICAO string  `json:"icao"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	// Station is the controlling unit as said ("Ruzyne Tower"), Frequency
	// its frequency as written ("118.105"); "" not known.
	Station   string      `json:"station,omitempty"`
	Frequency string      `json:"frequency,omitempty"`
	Points    []ZonePoint `json:"points,omitempty"`
}

// ZoneCrossing is one pass of a path through a controlled zone (Zones).
type ZoneCrossing struct {
	Airspace *Airspace    `json:"-"`
	ID       uint64       `json:"id"`
	Name     string       `json:"name"`
	Type     BoundaryType `json:"type"`
	// Surface: the zone starts at the surface (a control zone, CTR), its
	// floor within 100 m of the ground at Entry; else a terminal area
	// over it.
	Surface bool `json:"surface,omitempty"`
	// Airport is the ICAO of the ZoneAirport inside it, "" none; Station
	// and Frequency are that airport's, the frequency else the record's.
	Airport   string `json:"airport,omitempty"`
	Station   string `json:"station,omitempty"`
	Frequency string `json:"frequency,omitempty"`
	// Entry and Exit are where the path crosses the boundary (laterally,
	// or through the floor or ceiling), found to within a metre; their
	// distances along the path in metres. Start: the path starts inside
	// (Entry is its first point). Open: the path ends inside (Exit is its
	// last point).
	Entry       PathPoint `json:"entry"`
	EntryAlongM float64   `json:"entryAlongM"`
	Exit        PathPoint `json:"exit"`
	ExitAlongM  float64   `json:"exitAlongM"`
	Start       bool      `json:"start,omitempty"`
	Open        bool      `json:"open,omitempty"`
	// FloorM and CeilingM are the limits over Entry's ground, metres MSL.
	FloorM   float64 `json:"floorM"`
	CeilingM float64 `json:"ceilingM"`
	// Points are the airport's visual reporting points; EntryPoint and
	// ExitPoint the entry and exit points nearest to Entry and Exit (nil
	// with none, at a Start entry or an Open exit).
	Points     []ZonePoint `json:"points,omitempty"`
	EntryPoint *ZonePoint  `json:"entryPoint,omitempty"`
	ExitPoint  *ZonePoint  `json:"exitPoint,omitempty"`
}

// edgeSteps: bisections of a sample step for a boundary; 250 m / 2^9 is
// under half a metre.
const edgeSteps = 9

// Zones lists the controlled zones (class B, C and D records, floor to
// ceiling) that path enters, in order of entry along it: a crossing each
// time it goes in, so a path that leaves and comes back has two. Sampled
// as Route (RouteStep; RouteNeeds is ignored), each boundary then found
// between its samples. airports, nil for none, name who works each zone.
// For a straight track use Straight: s.Zones(Straight(p, track, 20), nil).
func (s *Store) Zones(path []PathPoint, airports []ZoneAirport, opts ...RouteOption) ([]ZoneCrossing, error) {
	o := routeOpts{stepM: routeStepM, needs: map[BoundaryType]Need{}}
	for _, f := range opts {
		f(&o)
	}
	if len(path) == 0 {
		return nil, nil
	}
	list, err := s.Area(pathBox(path))
	if err != nil {
		return nil, err
	}
	var cs []*Shape
	for _, a := range list {
		if a.NoLimits() || a.Type != ClassB && a.Type != ClassC && a.Type != ClassD {
			continue
		}
		if sh, err := s.Shape(a); err == nil {
			cs = append(cs, sh)
		}
	}
	var out []ZoneCrossing
	open := make([]int, len(cs)) // 1 + the index in out of the crossing under way, 0 none
	var prev PathPoint
	var prevAlong float64
	walk(path, o.stepM, func(p PathPoint, along float64, first bool) {
		for i, sh := range cs {
			now := sh.Contains(p.Lat, p.Lon, p.AltM, p.GroundM)
			switch {
			case now && open[i] == 0:
				z := ZoneCrossing{Airspace: sh.Airspace, ID: sh.Airspace.ID, Name: sh.Airspace.Name, Type: sh.Airspace.Type,
					Entry: p, Start: first}
				if !first {
					z.Entry, z.EntryAlongM = edge(sh, prev, prevAlong, p, along)
				}
				out = append(out, z)
				open[i] = len(out)
			case !now && open[i] != 0:
				z := &out[open[i]-1]
				z.Exit, z.ExitAlongM = edge(sh, prev, prevAlong, p, along)
				open[i] = 0
			}
		}
		prev, prevAlong = p, along
	})
	for _, k := range open {
		if k != 0 {
			out[k-1].Exit, out[k-1].ExitAlongM, out[k-1].Open = prev, prevAlong, true
		}
	}
	for i := range out {
		sh, _ := s.Shape(out[i].Airspace) // cached: a zone's has been built
		out[i].fill(sh, airports)
	}
	return out, nil
}

// edge is the boundary of sh between samples a and b (along aM and bM),
// one inside and one not: bisected to edgeSteps, the point on b's side.
func edge(sh *Shape, a PathPoint, aM float64, b PathPoint, bM float64) (PathPoint, float64) {
	b.Lon = near(b.Lon, a.Lon)
	in := func(p PathPoint) bool { return sh.Contains(p.Lat, p.Lon, p.AltM, p.GroundM) }
	aIn := in(a)
	lo, hi := 0.0, 1.0
	for range edgeSteps {
		m := (lo + hi) / 2
		if in(lerp(a, b, m)) == aIn {
			lo = m
		} else {
			hi = m
		}
	}
	return lerp(a, b, hi), aM + (bM-aM)*hi
}

// fill sets z's limits, airport, station, frequency and points.
func (z *ZoneCrossing) fill(sh *Shape, airports []ZoneAirport) {
	a := z.Airspace
	z.FloorM, z.CeilingM = a.Floor(z.Entry.GroundM), a.Ceiling(z.Entry.GroundM)
	z.Surface = z.FloorM <= z.Entry.GroundM+surfaceM
	z.Frequency = frequencyOf(a.Frequency)
	for _, ap := range airports {
		if !sh.Inside(ap.Lat, ap.Lon) {
			continue
		}
		z.Airport, z.Station = ap.ICAO, ap.Station
		if ap.Frequency != "" {
			z.Frequency = ap.Frequency
		}
		z.Points = ap.Points
		if !z.Start {
			z.EntryPoint = nearestEntry(ap.Points, z.Entry)
		}
		if !z.Open {
			z.ExitPoint = nearestEntry(ap.Points, z.Exit)
		}
		return
	}
}

// nearestEntry is the entry and exit point of pts nearest to p; nil none.
func nearestEntry(pts []ZonePoint, p PathPoint) *ZonePoint {
	var best *ZonePoint
	bestD := 0.0
	for i := range pts {
		if !pts[i].Entry {
			continue
		}
		d := distM(p, PathPoint{Lat: pts[i].Lat, Lon: pts[i].Lon})
		if best == nil || d < bestD {
			q := pts[i]
			best, bestD = &q, d
		}
	}
	return best
}
