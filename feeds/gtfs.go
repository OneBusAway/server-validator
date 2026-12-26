package feeds

import (
	"sort"
	"time"
	_ "time/tzdata" // the runtime image has no zoneinfo

	gtfs "github.com/OneBusAway/go-gtfs"
)

// ParsedStatic wraps a parsed static GTFS feed with lookup indexes used by the
// validator checks.
type ParsedStatic struct {
	Static      *gtfs.Static
	AgencyIDs   []string          // sorted, unique agency ids
	AgencyNames map[string]string // agency id -> name
	tripAgency  map[string]string // raw trip id -> agency id
	routeAgency map[string]string // raw route id -> agency id
	trips       map[string]*gtfs.ScheduledTrip
}

// ParseStatic parses a GTFS zip (bytes) and builds the agency indexes.
func ParseStatic(b []byte) (*ParsedStatic, error) {
	s, err := gtfs.ParseStatic(b, gtfs.ParseStaticOptions{})
	if err != nil {
		return nil, err
	}
	return parsedStaticFrom(s), nil
}

func parsedStaticFrom(s *gtfs.Static) *ParsedStatic {
	p := &ParsedStatic{
		Static:      s,
		AgencyNames: map[string]string{},
		tripAgency:  map[string]string{},
		routeAgency: map[string]string{},
		trips:       make(map[string]*gtfs.ScheduledTrip, len(s.Trips)),
	}
	seen := map[string]bool{}
	for i := range s.Agencies {
		a := &s.Agencies[i]
		p.AgencyNames[a.Id] = a.Name
		if !seen[a.Id] {
			seen[a.Id] = true
			p.AgencyIDs = append(p.AgencyIDs, a.Id)
		}
	}
	sort.Strings(p.AgencyIDs)
	for i := range s.Routes {
		r := &s.Routes[i]
		if r.Agency != nil {
			p.routeAgency[r.Id] = r.Agency.Id
		}
	}
	for i := range s.Trips {
		tr := &s.Trips[i]
		p.trips[tr.ID] = tr
		if tr.Route != nil && tr.Route.Agency != nil {
			p.tripAgency[tr.ID] = tr.Route.Agency.Id
		}
	}
	return p
}

// AgencyForTrip returns the GTFS agency id owning a raw trip id.
func (p *ParsedStatic) AgencyForTrip(tripID string) (string, bool) {
	a, ok := p.tripAgency[tripID]
	return a, ok
}

// AgencyForRoute returns the GTFS agency id owning a raw route id.
func (p *ParsedStatic) AgencyForRoute(routeID string) (string, bool) {
	a, ok := p.routeAgency[routeID]
	return a, ok
}

// IsLayover reports whether a vehicle that has finished prevTrip is waiting to
// start nextTrip: both run in the same block, prevTrip comes first, and nextTrip
// is not scheduled to have left yet. Arguments are raw trip ids. It is false when
// the schedule doesn't say.
func (p *ParsedStatic) IsLayover(prevTrip, nextTrip string, now time.Time) bool {
	prev, next := p.trips[prevTrip], p.trips[nextTrip]
	if prev == nil || next == nil || next.BlockID == "" || prev.BlockID != next.BlockID ||
		len(prev.StopTimes) == 0 || len(next.StopTimes) == 0 || len(p.Static.Agencies) == 0 {
		return false
	}
	starts := next.StopTimes[0].DepartureTime
	if prev.StopTimes[0].DepartureTime >= starts {
		return false
	}
	tz, err := time.LoadLocation(p.Static.Agencies[0].Timezone)
	if err != nil {
		return false
	}
	// GTFS times count from noon minus 12h and can pass 24h, so the trip may belong
	// to today or yesterday; the start nearest to now is the one being run.
	y, m, d := now.In(tz).Date()
	today := time.Date(y, m, d, 12, 0, 0, 0, tz).Add(starts - 12*time.Hour)
	yesterday := time.Date(y, m, d-1, 12, 0, 0, 0, tz).Add(starts - 12*time.Hour)
	start := today
	if yesterday.Sub(now).Abs() < today.Sub(now).Abs() {
		start = yesterday
	}
	return now.Before(start)
}

// ParseRealtime parses a GTFS-realtime feed, interpreting timestamps as UTC.
func ParseRealtime(b []byte) (*gtfs.Realtime, error) {
	return gtfs.ParseRealtime(b, &gtfs.ParseRealtimeOptions{Timezone: time.UTC})
}

// ParseStaticFromStruct builds a ParsedStatic from an already-constructed
// *gtfs.Static (used by tests; production code uses ParseStatic).
func ParseStaticFromStruct(s *gtfs.Static) (*ParsedStatic, error) {
	return parsedStaticFrom(s), nil
}
