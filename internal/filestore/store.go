// Package filestore keeps generated PDFs in memory for a bounded time so the
// caller can download them from a URL, which is what the pdf.co contract
// expects.
package filestore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ErrNotFound is returned by Get when no live entry has the requested id.
var ErrNotFound = errors.New("filestore: entry not found")

// ErrTooLarge is returned by Put when one file exceeds the whole byte budget.
var ErrTooLarge = errors.New("filestore: file is larger than the store budget")

// Entry is one stored file. Data is never mutated after Put.
type Entry struct {
	ID        string
	Name      string
	Data      []byte
	CreatedAt time.Time
}

// Store keeps entries in memory, expires them after the TTL and evicts the
// oldest entries first when the byte budget is exhausted.
type Store struct {
	mu       sync.Mutex
	entries  map[string]*Entry
	order    []string
	total    int64
	ttl      time.Duration
	maxBytes int64
	now      func() time.Time
}

// New returns a store that keeps entries for ttl and holds at most maxBytes.
func New(ttl time.Duration, maxBytes int64) *Store {
	if ttl <= 0 {
		ttl = time.Minute
	}
	return &Store{
		entries:  make(map[string]*Entry),
		ttl:      ttl,
		maxBytes: maxBytes,
		now:      time.Now,
	}
}

// Put stores data under a new random id and returns the stored entry.
func (s *Store) Put(name string, data []byte) (Entry, error) {
	size := int64(len(data))
	if s.maxBytes > 0 && size > s.maxBytes {
		return Entry{}, fmt.Errorf("%w: %d bytes does not fit in %d bytes", ErrTooLarge, size, s.maxBytes)
	}

	id, err := newID()
	if err != nil {
		return Entry{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneLocked()
	entry := &Entry{ID: id, Name: name, Data: data, CreatedAt: s.now()}
	s.entries[id] = entry
	s.order = append(s.order, id)
	s.total += size

	for s.maxBytes > 0 && s.total > s.maxBytes && len(s.order) > 1 {
		s.evictOldestLocked()
	}
	return *entry, nil
}

// Get returns the entry with the given id. A ".pdf" suffix is ignored, so both
// /files/<id> and /files/<id>.pdf resolve.
func (s *Store) Get(id string) (Entry, error) {
	id = strings.TrimSuffix(strings.TrimSpace(id), ".pdf")
	if id == "" {
		return Entry{}, ErrNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.entries[id]
	if !ok {
		return Entry{}, ErrNotFound
	}
	if s.expiredLocked(entry) {
		s.removeLocked(id)
		return Entry{}, ErrNotFound
	}
	return *entry, nil
}

// Cleanup removes expired entries and enforces the byte budget. It returns the
// number of entries it removed.
func (s *Store) Cleanup() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pruneLocked()
}

// Len reports how many entries the store holds.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	return len(s.entries)
}

// Bytes reports how many bytes of file content the store holds.
func (s *Store) Bytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	return s.total
}

// TTL reports how long an entry stays downloadable.
func (s *Store) TTL() time.Duration { return s.ttl }

// RunCleanup calls Cleanup on every tick until ctx ends.
func (s *Store) RunCleanup(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Cleanup()
		}
	}
}

func (s *Store) pruneLocked() int {
	removed := 0
	for id, entry := range s.entries {
		if s.expiredLocked(entry) {
			s.removeLocked(id)
			removed++
		}
	}
	for s.maxBytes > 0 && s.total > s.maxBytes && len(s.order) > 0 {
		if !s.evictOldestLocked() {
			break
		}
		removed++
	}
	return removed
}

func (s *Store) expiredLocked(entry *Entry) bool {
	return s.now().Sub(entry.CreatedAt) >= s.ttl
}

// evictOldestLocked drops the oldest entry and reports whether it removed one.
func (s *Store) evictOldestLocked() bool {
	for len(s.order) > 0 {
		id := s.order[0]
		s.order = s.order[1:]
		if _, ok := s.entries[id]; ok {
			s.removeLocked(id)
			return true
		}
	}
	return false
}

func (s *Store) removeLocked(id string) {
	entry, ok := s.entries[id]
	if !ok {
		return
	}
	delete(s.entries, id)
	s.total -= int64(len(entry.Data))
	if len(s.order) > 0 {
		kept := s.order[:0]
		for _, other := range s.order {
			if other != id {
				kept = append(kept, other)
			}
		}
		s.order = kept
	}
}

// newID returns a random 32 character identifier.
func newID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generating a file id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
