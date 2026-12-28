// Package retention chooses which snapshots to keep.
package retention

import (
	"fmt"
	"sort"
	"time"
)

// Snapshot is the minimum a snapshot must expose to be retained or pruned.
type Snapshot struct {
	ID        string
	CreatedAt time.Time
	Verified  bool
}

// Policy is the number of snapshots kept per bucket.
type Policy struct {
	DailyKeep    int
	WeeklyKeep   int
	IntradayKeep int
}

// Decision is one snapshot's fate.
type Decision struct {
	Snapshot Snapshot
	Bucket   string
	Keep     bool
	Reason   string
}

// Plan returns a decision for every snapshot. Only verified snapshots are
// eligible for pruning, the newest verified snapshot always survives, and
// nothing is pruned when no snapshot has been verified.
//
// daily_keep keeps the newest verified snapshot of each UTC day.
// weekly_keep keeps the newest verified snapshot of each ISO week.
// intraday_keep, when greater than zero, keeps the newest N verified snapshots
// regardless of calendar day. A snapshot survives if any enabled rule keeps it.
func Plan(snapshots []Snapshot, p Policy, now time.Time) []Decision {
	ordered := make([]Snapshot, len(snapshots))
	copy(ordered, snapshots)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
			return ordered[i].ID > ordered[j].ID
		}
		return ordered[i].CreatedAt.After(ordered[j].CreatedAt)
	})

	decisions := make([]Decision, 0, len(ordered))
	if len(ordered) == 0 {
		return decisions
	}

	keep := map[string]string{}

	var dailyCandidates []Snapshot
	seenDay := map[string]bool{}
	var weeklyCandidates []Snapshot
	seenWeek := map[string]bool{}
	var verified []Snapshot

	for _, s := range ordered {
		if !s.Verified {
			continue
		}
		verified = append(verified, s)
		day := s.CreatedAt.UTC().Format("2006-01-02")
		if !seenDay[day] {
			seenDay[day] = true
			dailyCandidates = append(dailyCandidates, s)
		}
		week := isoWeekKey(s.CreatedAt.UTC())
		if !seenWeek[week] {
			seenWeek[week] = true
			weeklyCandidates = append(weeklyCandidates, s)
		}
	}

	if p.IntradayKeep > 0 {
		for i, s := range verified {
			if i < p.IntradayKeep {
				keep[s.ID] = "intraday retention"
			}
		}
	}
	for i, s := range dailyCandidates {
		if i < p.DailyKeep {
			if _, already := keep[s.ID]; !already {
				keep[s.ID] = "daily retention"
			}
		}
	}
	for i, s := range weeklyCandidates {
		if i < p.WeeklyKeep {
			if _, already := keep[s.ID]; !already {
				keep[s.ID] = "weekly retention"
			}
		}
	}

	var newestVerified string
	for _, s := range ordered {
		if s.Verified {
			newestVerified = s.ID
			break
		}
	}
	if newestVerified != "" {
		if _, already := keep[newestVerified]; !already {
			keep[newestVerified] = "newest verified snapshot"
		}
	}

	for _, s := range ordered {
		reason, kept := keep[s.ID]
		if !s.Verified {
			reason = "unverified snapshots are never pruned"
			kept = true
		}
		if !kept {
			reason = "outside retention"
		}
		bucket := "daily"
		switch reason {
		case "weekly retention":
			bucket = "weekly"
		case "intraday retention":
			bucket = "intraday"
		case "newest verified snapshot":
			bucket = "newest"
		case "unverified snapshots are never pruned":
			bucket = "unverified"
		case "outside retention":
			bucket = "prune"
		}
		decisions = append(decisions, Decision{
			Snapshot: s,
			Bucket:   bucket,
			Keep:     kept,
			Reason:   reason,
		})
	}
	return decisions
}

// Prune returns the snapshot IDs a prune would delete.
func Prune(snapshots []Snapshot, p Policy, now time.Time) []string {
	var doomed []string
	for _, d := range Plan(snapshots, p, now) {
		if !d.Keep {
			doomed = append(doomed, d.Snapshot.ID)
		}
	}
	return doomed
}

func isoWeekKey(t time.Time) string {
	year, week := t.ISOWeek()
	return fmt.Sprintf("%d-W%02d", year, week)
}
