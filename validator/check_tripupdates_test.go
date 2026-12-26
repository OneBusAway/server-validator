package validator

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	gtfs "github.com/OneBusAway/go-gtfs"

	"github.com/onebusaway/oba-validator/feeds"
)

func TestTripUpdateSamplingFound(t *testing.T) {
	client := arrivalsClient(t, `{"data":{"entry":{"arrivalsAndDepartures":[{"stopId":"1_ST1","tripId":"1_T1","vehicleId":"1_V1","routeId":"1_R1"}]}}}`)
	vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
	results := tripUpdateSamplingCheck{}.Run(context.Background(), vc, tripUpdateSrcForStop())
	assertFirstStatus(t, results, Pass, "predicted trip present at stop")
}

func TestTripUpdateSamplingAbsentFails(t *testing.T) {
	// Arrivals exist, but for a DIFFERENT trip than the feed predicts.
	client := arrivalsClient(t, `{"data":{"entry":{"arrivalsAndDepartures":[{"stopId":"1_ST1","tripId":"1_OTHER"}]}}}`)
	vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
	results := tripUpdateSamplingCheck{}.Run(context.Background(), vc, tripUpdateSrcForStop())
	assertFirstStatus(t, results, Fail, "predicted trip absent from arrivals")
}

func TestTripUpdateSamplingNilStaticNoPanic(t *testing.T) {
	client := arrivalsClient(t, `{"data":{"entry":{"arrivalsAndDepartures":[]}}}`)
	src := &SourceContext{
		Label:      "ds0",
		PrepErrors: map[string]error{},
		Static:     nil, // no static GTFS for this source
		TripUpdates: &gtfs.Realtime{Trips: []gtfs.Trip{{
			ID:              gtfs.TripID{ID: "T1"},
			StopTimeUpdates: []gtfs.StopTimeUpdate{{StopID: strp("ST1"), Arrival: &gtfs.StopTimeEvent{}}},
		}}},
	}
	vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
	// Must not panic.
	_ = tripUpdateSamplingCheck{}.Run(context.Background(), vc, src)
}

func TestTripUpdateSampling404StopWarns(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })
	vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
	results := tripUpdateSamplingCheck{}.Run(context.Background(), vc, tripUpdateSrcForStop())
	assertFirstStatus(t, results, Warn, "404 on stop should Warn not Fail")
}

// A `null` arrivals response (nil SDK response, nil error) must not be mistaken
// for "predicted trip absent" and Fail — it is an unconfirmed query, so Warn.
func TestTripUpdateNullArrivalsResponseWarns(t *testing.T) {
	client := arrivalsClient(t, `null`)
	vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
	results := tripUpdateSamplingCheck{}.Run(context.Background(), vc, tripUpdateSrcForStop())
	assertFirstStatus(t, results, Warn, "null arrivals response")
}

// The API lists a trip only at stops it is due at around now, so the check must
// ask about one of those: not a stop already passed, nor one hours away.
func TestTripUpdateSamplingAsksAboutUpcomingStop(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "1_NEXT") {
			w.Write([]byte(`{"data":{"entry":{"arrivalsAndDepartures":[{"tripId":"1_T1"}]}}}`))
			return
		}
		w.Write([]byte(`{"data":{"entry":{"arrivalsAndDepartures":[]}}}`))
	})
	src := tripUpdateSrcForStop()
	src.TripUpdates.Trips[0].StopTimeUpdates = []gtfs.StopTimeUpdate{
		{StopID: strp("PASSED"), Departure: predictedIn(-20 * time.Minute)},
		{StopID: strp("NEXT"), Arrival: predictedIn(4 * time.Minute)},
		{StopID: strp("LATER"), Arrival: predictedIn(50 * time.Minute)},
	}
	vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
	results := tripUpdateSamplingCheck{}.Run(context.Background(), vc, src)
	assertFirstStatus(t, results, Pass, "trip listed at its next stop")
}

func TestTripUpdateSamplingNothingDueSoonWarns(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected query %s", r.URL.Path) })
	src := tripUpdateSrcForStop()
	src.TripUpdates.Trips[0].StopTimeUpdates = []gtfs.StopTimeUpdate{
		{StopID: strp("PASSED"), Departure: predictedIn(-20 * time.Minute)},
		{StopID: strp("LATER"), Arrival: predictedIn(2 * time.Hour)},
	}
	vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
	results := tripUpdateSamplingCheck{}.Run(context.Background(), vc, src)
	assertFirstStatus(t, results, Warn, "no trip due soon")
}

// With delays only there is no telling whether the trip is due at the stop now,
// so its absence is unconfirmed rather than a server failure.
func TestTripUpdateSamplingDelayOnlyAbsentWarns(t *testing.T) {
	client := arrivalsClient(t, `{"data":{"entry":{"arrivalsAndDepartures":[]}}}`)
	src := tripUpdateSrcForStop()
	delay := 2 * time.Minute
	src.TripUpdates.Trips[0].StopTimeUpdates[0].Arrival = &gtfs.StopTimeEvent{Delay: &delay}
	vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
	results := tripUpdateSamplingCheck{}.Run(context.Background(), vc, src)
	assertFirstStatus(t, results, Warn, "delay-only trip absent")
}

// Agency 40 runs T1, but the feed's stops are served under agency 1.
func TestTripUpdateSamplingFindsStopUnderAnotherAgency(t *testing.T) {
	for _, tc := range []struct {
		body string
		want Status
	}{
		{`{"data":{"entry":{"arrivalsAndDepartures":[{"tripId":"40_T1"}]}}}`, Pass},
		{`{"data":{"entry":{"arrivalsAndDepartures":[]}}}`, Fail},
	} {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.URL.Path, "/1_ST1") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(tc.body))
		})
		st := gtfs.Agency{Id: "40"}
		route := gtfs.Route{Id: "R1", Agency: &st}
		static, err := feeds.ParseStaticFromStruct(&gtfs.Static{
			Agencies: []gtfs.Agency{{Id: "KCM"}, st},
			Routes:   []gtfs.Route{route},
			Trips:    []gtfs.ScheduledTrip{{ID: "T1", Route: &route}},
		})
		if err != nil {
			t.Fatal(err)
		}
		src := tripUpdateSrcForStop()
		src.Static = static
		vc := &ValidationContext{Config: cfgForTest("test"), Client: client}
		results := tripUpdateSamplingCheck{}.Run(context.Background(), vc, src)
		assertFirstStatus(t, results, tc.want, "stop served under the feed's other agency")
	}
}
