package feeds

import (
	"archive/zip"
	"bytes"
	"testing"
	"time"
)

// buildZip writes a minimal GTFS zip with the given files.
func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseStaticIndexes(t *testing.T) {
	zip := buildZip(t, map[string]string{
		"agency.txt":     "agency_id,agency_name,agency_url,agency_timezone\nKCM,Metro Transit,https://kcm,America/Los_Angeles\n",
		"routes.txt":     "route_id,agency_id,route_short_name,route_long_name,route_type\nR1,KCM,1,One,3\n",
		"trips.txt":      "route_id,service_id,trip_id\nR1,S1,T1\n",
		"stops.txt":      "stop_id,stop_name,stop_lat,stop_lon\nST1,Stop 1,47.6,-122.3\n",
		"calendar.txt":   "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\nS1,1,1,1,1,1,0,0,20240101,20251231\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\nT1,08:00:00,08:00:00,ST1,1\n",
	})
	p, err := ParseStatic(zip)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.AgencyIDs) != 1 || p.AgencyIDs[0] != "KCM" {
		t.Errorf("AgencyIDs=%v", p.AgencyIDs)
	}
	if p.AgencyNames["KCM"] != "Metro Transit" {
		t.Errorf("name=%q", p.AgencyNames["KCM"])
	}
	if a, ok := p.AgencyForTrip("T1"); !ok || a != "KCM" {
		t.Errorf("AgencyForTrip=%q,%v", a, ok)
	}
	if a, ok := p.AgencyForRoute("R1"); !ok || a != "KCM" {
		t.Errorf("AgencyForRoute=%q,%v", a, ok)
	}
}

func TestIsLayover(t *testing.T) {
	zip := buildZip(t, map[string]string{
		"agency.txt":   "agency_id,agency_name,agency_url,agency_timezone\nKCM,Metro Transit,https://kcm,America/Los_Angeles\n",
		"routes.txt":   "route_id,agency_id,route_short_name,route_long_name,route_type\nR1,KCM,1,One,3\n",
		"trips.txt":    "route_id,service_id,trip_id,block_id\nR1,S1,PREV,B1\nR1,S1,NEXT,B1\nR1,S1,LATE,B1\nR1,S1,OTHER,B2\nR1,S1,NOBLOCK,\n",
		"stops.txt":    "stop_id,stop_name,stop_lat,stop_lon\nST1,Stop 1,47.6,-122.3\nST2,Stop 2,47.7,-122.3\n",
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday,start_date,end_date\nS1,1,1,1,1,1,1,1,20260101,20271231\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"PREV,09:00:00,09:00:00,ST1,1\nPREV,10:00:00,10:00:00,ST2,2\n" +
			"NEXT,10:30:00,10:30:00,ST2,1\nNEXT,11:30:00,11:30:00,ST1,2\n" +
			"LATE,25:10:00,25:10:00,ST1,1\nLATE,25:40:00,25:40:00,ST2,2\n" +
			"OTHER,09:00:00,09:00:00,ST1,1\nOTHER,10:00:00,10:00:00,ST2,2\n" +
			"NOBLOCK,09:00:00,09:00:00,ST1,1\nNOBLOCK,10:00:00,10:00:00,ST2,2\n",
	})
	p, err := ParseStatic(zip)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, prev, next, now string
		want                  bool
	}{
		{"waiting for the next trip", "PREV", "NEXT", "2026-12-26T10:25:00-08:00", true},
		{"next trip already under way", "PREV", "NEXT", "2026-12-26T10:35:00-08:00", false},
		{"order reversed", "NEXT", "PREV", "2026-12-26T08:55:00-08:00", false},
		{"other block", "OTHER", "NEXT", "2026-12-26T10:25:00-08:00", false},
		{"no block", "NOBLOCK", "NEXT", "2026-12-26T10:25:00-08:00", false},
		{"unknown trip", "GONE", "NEXT", "2026-12-26T10:25:00-08:00", false},
		{"past midnight, waiting", "NEXT", "LATE", "2026-12-27T01:05:00-08:00", true},
		{"past midnight, under way", "NEXT", "LATE", "2026-12-27T01:15:00-08:00", false},
	} {
		now, err := time.Parse(time.RFC3339, tc.now)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.IsLayover(tc.prev, tc.next, now); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
