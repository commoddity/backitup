package retention

import (
	"testing"
	"time"
)

func day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 3, 0, 0, 0, time.UTC)
}

func ids(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, v := range list {
		out[v] = true
	}
	return out
}

func TestPruneKeepsDailyAndWeekly(t *testing.T) {
	tests := []struct {
		name       string
		snapshots  []Snapshot
		policy     Policy
		wantPruned []string
		wantKept   []string
	}{
		{
			name: "one snapshot per day under the daily limit",
			snapshots: []Snapshot{
				{ID: "2026-01-03", CreatedAt: day(2026, 1, 3), Verified: true},
				{ID: "2026-01-02", CreatedAt: day(2026, 1, 2), Verified: true},
			},
			policy:   Policy{DailyKeep: 7, WeeklyKeep: 4},
			wantKept: []string{"2026-01-03", "2026-01-02"},
		},
		{
			name: "daily limit reached prunes the oldest verified",
			snapshots: []Snapshot{
				{ID: "2026-01-04", CreatedAt: day(2026, 1, 4), Verified: true},
				{ID: "2026-01-03", CreatedAt: day(2026, 1, 3), Verified: true},
				{ID: "2026-01-02", CreatedAt: day(2026, 1, 2), Verified: true},
			},
			policy:     Policy{DailyKeep: 2, WeeklyKeep: 0},
			wantPruned: []string{"2026-01-02"},
		},
		{
			name: "unverified snapshots are never pruned",
			snapshots: []Snapshot{
				{ID: "2026-01-04", CreatedAt: day(2026, 1, 4), Verified: true},
				{ID: "2026-01-03", CreatedAt: day(2026, 1, 3), Verified: false},
				{ID: "2026-01-02", CreatedAt: day(2026, 1, 2), Verified: true},
			},
			policy:     Policy{DailyKeep: 1, WeeklyKeep: 0},
			wantPruned: []string{"2026-01-02"},
			wantKept:   []string{"2026-01-04", "2026-01-03"},
		},
		{
			name: "weekly retention rescues a snapshot past the daily window",
			snapshots: []Snapshot{
				{ID: "2026-01-12", CreatedAt: day(2026, 1, 12), Verified: true},
				{ID: "2026-01-05", CreatedAt: day(2026, 1, 5), Verified: true},
			},
			policy:   Policy{DailyKeep: 1, WeeklyKeep: 4},
			wantKept: []string{"2026-01-12", "2026-01-05"},
		},
		{
			name: "nothing is pruned when nothing is verified",
			snapshots: []Snapshot{
				{ID: "2026-01-04", CreatedAt: day(2026, 1, 4), Verified: false},
				{ID: "2026-01-03", CreatedAt: day(2026, 1, 3), Verified: false},
			},
			policy:   Policy{DailyKeep: 1, WeeklyKeep: 0},
			wantKept: []string{"2026-01-04", "2026-01-03"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ids(Prune(tt.snapshots, tt.policy, day(2026, 1, 20)))
			for _, want := range tt.wantPruned {
				if !got[want] {
					t.Errorf("expected %s to be pruned; pruned=%v", want, got)
				}
			}
			for _, keep := range tt.wantKept {
				if got[keep] {
					t.Errorf("expected %s to be kept; pruned=%v", keep, got)
				}
			}
		})
	}
}

func TestPlanKeepsNewestVerified(t *testing.T) {
	snapshots := []Snapshot{
		{ID: "newest", CreatedAt: day(2026, 1, 10), Verified: true},
		{ID: "older", CreatedAt: day(2026, 1, 9), Verified: true},
	}
	decisions := Plan(snapshots, Policy{DailyKeep: 0, WeeklyKeep: 0}, day(2026, 1, 20))
	for _, d := range decisions {
		if d.Snapshot.ID == "newest" {
			if !d.Keep {
				t.Fatal("newest verified snapshot was not kept")
			}
			if d.Reason != "newest verified snapshot" {
				t.Errorf("reason = %q", d.Reason)
			}
		}
		if d.Snapshot.ID == "older" && d.Keep {
			t.Error("older snapshot kept despite zero retention")
		}
	}
}

func TestPruneEmpty(t *testing.T) {
	if got := Prune(nil, Policy{DailyKeep: 7, WeeklyKeep: 4}, time.Now()); len(got) != 0 {
		t.Errorf("expected no prunes, got %v", got)
	}
}

func TestDailyKeepDropsMorningSnapshotOnTheSameUTCDay(t *testing.T) {
	morning := time.Date(2026, 12, 27, 8, 0, 1, 0, time.UTC)
	evening := time.Date(2026, 12, 27, 20, 0, 1, 0, time.UTC)
	snapshots := []Snapshot{
		{ID: "20261227T200001Z", CreatedAt: evening, Verified: true},
		{ID: "20261227T080001Z", CreatedAt: morning, Verified: true},
	}
	got := ids(Prune(snapshots, Policy{DailyKeep: 7, WeeklyKeep: 4}, evening))
	if !got["20261227T080001Z"] {
		t.Fatal("0.1.1 daily buckets keep only the newest verified snapshot of a UTC day")
	}
	if got["20261227T200001Z"] {
		t.Fatal("evening snapshot should survive")
	}
}

func TestIntradayKeepRetainsTwiceDailySnapshots(t *testing.T) {
	var snapshots []Snapshot
	for day := 21; day <= 27; day++ {
		morning := time.Date(2026, 12, day, 8, 0, 1, 0, time.UTC)
		evening := time.Date(2026, 12, day, 20, 0, 1, 0, time.UTC)
		snapshots = append(snapshots,
			Snapshot{ID: morning.Format("20060102T150405Z"), CreatedAt: morning, Verified: true},
			Snapshot{ID: evening.Format("20060102T150405Z"), CreatedAt: evening, Verified: true},
		)
	}
	policy := Policy{DailyKeep: 7, WeeklyKeep: 4, IntradayKeep: 14}
	pruned := ids(Prune(snapshots, policy, time.Date(2026, 12, 27, 20, 0, 1, 0, time.UTC)))
	if pruned["20261227T080001Z"] || pruned["20261227T200001Z"] {
		t.Fatalf("intraday keep dropped a same-day restore point: %v", pruned)
	}
	if len(pruned) != 0 {
		t.Fatalf("expected 14 twice-daily snapshots to survive, pruned %v", pruned)
	}

	decisions := Plan(snapshots, policy, time.Date(2026, 12, 27, 20, 0, 1, 0, time.UTC))
	found := false
	for _, d := range decisions {
		if d.Snapshot.ID == "20261227T080001Z" {
			found = true
			if !d.Keep || d.Reason != "intraday retention" {
				t.Errorf("morning decision = %+v", d)
			}
		}
	}
	if !found {
		t.Fatal("morning snapshot missing from the plan")
	}
}

func TestPlanDoomedReason(t *testing.T) {
	snapshots := []Snapshot{
		{ID: "newest", CreatedAt: day(2026, 1, 10), Verified: true},
		{ID: "older", CreatedAt: day(2026, 1, 9), Verified: true},
	}
	for _, d := range Plan(snapshots, Policy{DailyKeep: 1, WeeklyKeep: 0}, day(2026, 1, 20)) {
		if d.Snapshot.ID == "older" && (d.Keep || d.Reason != "outside retention") {
			t.Errorf("older decision = %+v", d)
		}
	}
}
