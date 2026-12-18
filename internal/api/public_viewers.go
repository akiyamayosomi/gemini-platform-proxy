package api

import (
	"encoding/hex"
	"sync"
	"time"
)

const publicViewerTTL = 30 * time.Second

// publicViewers 在内存中统计近期在线页面用户数。
type publicViewers struct {
	mu      sync.Mutex
	seen    map[[16]byte]time.Time
	sweepAt time.Time
}

func (v *publicViewers) count(id string, now time.Time) int {
	var key [16]byte
	valid := len(id) == hex.EncodedLen(len(key))
	if valid {
		_, err := hex.Decode(key[:], []byte(id))
		valid = err == nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if !now.Before(v.sweepAt) {
		for key, expires := range v.seen {
			if !now.Before(expires) {
				delete(v.seen, key)
			}
		}
		v.sweepAt = now.Add(time.Second)
	}
	if valid && (len(v.seen) < 10000 || !v.seen[key].IsZero()) {
		if v.seen == nil {
			v.seen = make(map[[16]byte]time.Time)
		}
		v.seen[key] = now.Add(publicViewerTTL)
	}
	return len(v.seen)
}
