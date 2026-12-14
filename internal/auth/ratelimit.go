package auth

import (
	"sync"
	"time"
)

// RateLimiter bounds failed authentication attempts by client IP and username.
type RateLimiter struct {
	mu           sync.Mutex
	window       time.Duration
	maxPerPair   int
	maxPerIP     int
	pairFailures map[string][]time.Time
	ipFailures   map[string][]time.Time
}

func NewRateLimiter(window time.Duration, maxPerPair, maxPerIP int) *RateLimiter {
	if window <= 0 {
		window = 5 * time.Minute
	}
	if maxPerPair <= 0 {
		maxPerPair = 10
	}
	if maxPerIP <= 0 {
		maxPerIP = 30
	}
	return &RateLimiter{
		window:       window,
		maxPerPair:   maxPerPair,
		maxPerIP:     maxPerIP,
		pairFailures: map[string][]time.Time{},
		ipFailures:   map[string][]time.Time{},
	}
}

func (r *RateLimiter) prune(list []time.Time, cutoff time.Time) []time.Time {
	keep := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	return keep
}

func (r *RateLimiter) Allow(ip, username string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cutoff := time.Now().Add(-r.window)
	ipList := r.prune(r.ipFailures[ip], cutoff)
	if len(ipList) == 0 {
		delete(r.ipFailures, ip)
	} else {
		r.ipFailures[ip] = ipList
	}
	if len(ipList) >= r.maxPerIP {
		return false
	}
	key := ip + "|" + username
	pairList := r.prune(r.pairFailures[key], cutoff)
	if len(pairList) == 0 {
		delete(r.pairFailures, key)
	} else {
		r.pairFailures[key] = pairList
	}
	return len(pairList) < r.maxPerPair
}

func (r *RateLimiter) RecordFailure(ip, username string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-r.window)
	r.ipFailures[ip] = append(r.prune(r.ipFailures[ip], cutoff), now)
	key := ip + "|" + username
	r.pairFailures[key] = append(r.prune(r.pairFailures[key], cutoff), now)
}

func (r *RateLimiter) RecordSuccess(ip, username string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pairFailures, ip+"|"+username)
}
