package validator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	gtfs "github.com/OneBusAway/go-gtfs"
	onebusaway "github.com/OneBusAway/go-sdk"
)

// arrivalsLookahead bounds how far ahead a sampled prediction may be. It stays
// inside the 35 minutes arrivals-and-departures-for-stop returns by default, so
// a trip missing from the response is evidence rather than a window edge.
const arrivalsLookahead = 30 * time.Minute

type tripUpdateSamplingCheck struct{}

func (tripUpdateSamplingCheck) Name() string { return "trip-update-sampling" }

func (tripUpdateSamplingCheck) Run(ctx context.Context, vc *ValidationContext, src *SourceContext) []Result {
	const name = "trip-update-sampling"
	key := vc.Config.APIKey
	if err := src.PrepErrors["tripUpdates"]; err != nil {
		return []Result{{Check: name, Source: src.Label, Status: Fail, Message: "trip updates feed unavailable: " + redact(err, key)}}
	}
	if src.TripUpdates == nil || len(src.TripUpdates.Trips) == 0 {
		return []Result{{Check: name, Source: src.Label, Status: Warn, Message: "no trip updates in feed to sample"}}
	}

	type sampleTrip struct {
		trip  gtfs.Trip
		stop  string
		timed bool
	}
	now := time.Now()
	hasPrediction := false
	var usable []sampleTrip
	for _, tr := range src.TripUpdates.Trips {
		stop, timed, predicted := samplableStop(tr, now)
		hasPrediction = hasPrediction || predicted
		if stop != "" {
			usable = append(usable, sampleTrip{trip: tr, stop: stop, timed: timed})
		}
	}
	if !hasPrediction {
		return []Result{{Check: name, Source: src.Label, Status: Warn, Message: "no trip update has a predicted stop-time"}}
	}
	if len(usable) == 0 {
		return []Result{{Check: name, Source: src.Label, Status: Warn,
			Message: fmt.Sprintf("no trip update predicts a stop in the next %d minutes", int(arrivalsLookahead.Minutes()))}}
	}
	sample := sampleByID(usable, vc.Config.SampleSize, func(s sampleTrip) string { return s.trip.ID.ID })

	var out []Result
	for _, st := range sample {
		tr, rawStop := st.trip, st.stop
		agency := ""
		if src.Static != nil {
			if gid, ok := src.Static.AgencyForTrip(tr.ID.ID); ok {
				agency, _ = src.MapAgency(gid)
			} else if tr.ID.RouteID != "" {
				if gid, ok := src.Static.AgencyForRoute(tr.ID.RouteID); ok {
					agency, _ = src.MapAgency(gid)
				}
			}
		}

		ad, obaStop, bad := queryFeedStop(ctx, vc, src, name, agency, rawStop)
		if bad != nil {
			out = append(out, *bad)
			continue
		}
		found := false
		for _, adp := range ad.Data.Entry.ArrivalsAndDepartures {
			if IDMatch(adp.TripID, tr.ID.ID, agency) {
				found = true
				break
			}
		}
		switch {
		case found:
			out = append(out, Result{Check: name, Source: src.Label, Status: Pass,
				Message: fmt.Sprintf("predicted trip %q present at stop %q", tr.ID.ID, rawStop)})
		case !st.timed:
			out = append(out, Result{Check: name, Source: src.Label, Status: Warn,
				Message: fmt.Sprintf("trip %q absent from arrivals at stop %q, but the feed gives no time to tell whether it is due there now", tr.ID.ID, rawStop),
				Details: map[string]any{"feedTripId": tr.ID.ID, "stopId": obaStop}})
		default:
			out = append(out, Result{Check: name, Source: src.Label, Status: Fail,
				Message: fmt.Sprintf("trip %q predicted in feed but absent from arrivals at stop %q", tr.ID.ID, rawStop),
				Details: map[string]any{"feedTripId": tr.ID.ID, "stopId": obaStop}})
		}
	}
	return out
}

// samplableStop picks the stop at which the API should be listing tr now: the
// first one predicted between now and arrivalsLookahead. Stops the trip has
// passed, or won't reach until later, are rightly absent from the API. A feed
// that predicts delays only has no times to choose by, so its first predicted
// stop is returned with timed=false. stop is "" when the trip has none to offer;
// predicted reports whether it had any prediction at all.
func samplableStop(tr gtfs.Trip, now time.Time) (stop string, timed, predicted bool) {
	untimed := ""
	for _, stu := range tr.StopTimeUpdates {
		if stu.StopID == nil || (stu.Arrival == nil && stu.Departure == nil) {
			continue
		}
		predicted = true
		at := stu.GetDeparture().Time
		if at == nil {
			at = stu.GetArrival().Time
		}
		if at == nil {
			if untimed == "" {
				untimed = *stu.StopID
			}
			continue
		}
		timed = true
		if !at.Before(now) && !at.After(now.Add(arrivalsLookahead)) {
			return *stu.StopID, true, true
		}
	}
	if timed {
		return "", true, true
	}
	return untimed, false, predicted
}

// queryFeedStop queries arrivals for a raw feed stop. OBA prefixes a feed's stops
// with a single agency, which in a multi-agency feed need not be the one running
// the trip, so when the server doesn't know the stop under tripAgency the feed's
// other agencies are tried. It returns the OBA stop id the outcome is about.
func queryFeedStop(ctx context.Context, vc *ValidationContext, src *SourceContext, check, tripAgency, rawStop string) (*onebusaway.ArrivalAndDepartureListResponse, string, *Result) {
	agencies := []string{tripAgency}
	if src.Static != nil {
		for _, gid := range src.Static.AgencyIDs {
			if oba, _ := src.MapAgency(gid); oba != tripAgency {
				agencies = append(agencies, oba)
			}
		}
	}
	var firstStop string
	var firstBad *Result
	for _, agency := range agencies {
		obaStop := PrefixedID(agency, rawStop)
		ad, bad, err := queryArrivals(ctx, vc, check, src.Label, obaStop)
		var apiErr *onebusaway.Error
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
			return ad, obaStop, bad
		}
		if firstBad == nil {
			firstStop, firstBad = obaStop, bad
		}
	}
	return nil, firstStop, firstBad
}
