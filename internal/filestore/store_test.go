package filestore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func newTestStore(ttl time.Duration, maxBytes int64) (*Store, *fakeClock) {
	clock := &fakeClock{now: time.Date(2025, 12, 8, 12, 0, 0, 0, time.UTC)}
	store := New(ttl, maxBytes)
	store.now = clock.Now
	return store, clock
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestPutAndGet(t *testing.T) {
	store, _ := newTestStore(time.Minute, 1<<20)

	entry, err := store.Put("Comprobante de Pago.pdf", []byte("%PDF-1.4 test"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if len(entry.ID) != 32 {
		t.Errorf("id = %q, want 32 hex characters", entry.ID)
	}
	if entry.Name != "Comprobante de Pago.pdf" {
		t.Errorf("name = %q", entry.Name)
	}

	got, err := store.Get(entry.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got.Data) != "%PDF-1.4 test" {
		t.Errorf("data = %q", got.Data)
	}
	if store.Len() != 1 || store.Bytes() != int64(len(got.Data)) {
		t.Errorf("Len = %d, Bytes = %d", store.Len(), store.Bytes())
	}
}

func TestGetAcceptsThePDFSuffix(t *testing.T) {
	store, _ := newTestStore(time.Minute, 1<<20)
	entry, err := store.Put("a.pdf", []byte("x"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	for _, id := range []string{entry.ID, entry.ID + ".pdf"} {
		if _, err := store.Get(id); err != nil {
			t.Errorf("Get(%q): %v", id, err)
		}
	}
}

func TestGetUnknownId(t *testing.T) {
	store, _ := newTestStore(time.Minute, 1<<20)
	for _, id := range []string{"", "   ", "missing", "0123456789abcdef0123456789abcdef"} {
		if _, err := store.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v, want ErrNotFound", id, err)
		}
	}
}

func TestEntriesExpire(t *testing.T) {
	store, clock := newTestStore(time.Minute, 1<<20)
	entry, err := store.Put("a.pdf", []byte("x"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	clock.Advance(time.Minute - time.Second)
	if _, err := store.Get(entry.ID); err != nil {
		t.Errorf("Get before the TTL: %v", err)
	}

	clock.Advance(2 * time.Second)
	if _, err := store.Get(entry.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after the TTL = %v, want ErrNotFound", err)
	}
	if store.Len() != 0 || store.Bytes() != 0 {
		t.Errorf("Len = %d, Bytes = %d, want an empty store", store.Len(), store.Bytes())
	}
}

func TestCleanupRemovesExpiredEntries(t *testing.T) {
	store, clock := newTestStore(time.Minute, 1<<20)
	for i := range 3 {
		if _, err := store.Put(fmt.Sprintf("%d.pdf", i), []byte("x")); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	if removed := store.Cleanup(); removed != 0 {
		t.Errorf("Cleanup() = %d before the TTL, want 0", removed)
	}

	clock.Advance(2 * time.Minute)
	if removed := store.Cleanup(); removed != 3 {
		t.Errorf("Cleanup() = %d after the TTL, want 3", removed)
	}
	if store.Len() != 0 || store.Bytes() != 0 {
		t.Errorf("Len = %d, Bytes = %d, want an empty store", store.Len(), store.Bytes())
	}
}

func TestEvictsTheOldestEntryWhenFull(t *testing.T) {
	store, _ := newTestStore(time.Hour, 30)

	first, err := store.Put("first.pdf", make([]byte, 10))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	second, err := store.Put("second.pdf", make([]byte, 10))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	third, err := store.Put("third.pdf", make([]byte, 10))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	if store.Bytes() != 30 || store.Len() != 3 {
		t.Fatalf("Bytes = %d, Len = %d, want 30 and 3", store.Bytes(), store.Len())
	}

	// One more entry pushes the store over its budget.
	fourth, err := store.Put("fourth.pdf", make([]byte, 10))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if store.Len() != 3 || store.Bytes() != 30 {
		t.Errorf("Bytes = %d, Len = %d, want the store capped at 30 bytes", store.Bytes(), store.Len())
	}
	if _, err := store.Get(first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the oldest entry survived eviction: %v", err)
	}
	for _, id := range []string{second.ID, third.ID, fourth.ID} {
		if _, err := store.Get(id); err != nil {
			t.Errorf("Get(%q) after eviction: %v", id, err)
		}
	}
}

func TestPutRejectsAFileLargerThanTheBudget(t *testing.T) {
	store, _ := newTestStore(time.Hour, 10)
	if _, err := store.Put("big.pdf", make([]byte, 11)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Put = %v, want ErrTooLarge", err)
	}
	if store.Len() != 0 {
		t.Errorf("Len = %d, want 0", store.Len())
	}
}

func TestIdsAreUnique(t *testing.T) {
	store, _ := newTestStore(time.Hour, 1<<20)
	seen := make(map[string]bool)
	for range 100 {
		entry, err := store.Put("a.pdf", []byte("x"))
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		if seen[entry.ID] {
			t.Fatalf("duplicate id %q", entry.ID)
		}
		seen[entry.ID] = true
	}
}

func TestConcurrentPutAndGet(t *testing.T) {
	store, _ := newTestStore(time.Hour, 1<<20)

	var wg sync.WaitGroup
	ids := make(chan string, 50)
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entry, err := store.Put("a.pdf", []byte("data"))
			if err != nil {
				t.Errorf("Put: %v", err)
				return
			}
			ids <- entry.ID
		}()
	}
	wg.Wait()
	close(ids)

	for id := range ids {
		if _, err := store.Get(id); err != nil {
			t.Errorf("Get(%q): %v", id, err)
		}
	}
	if store.Len() != 50 {
		t.Errorf("Len = %d, want 50", store.Len())
	}
}

func TestRunCleanupStopsWithTheContext(t *testing.T) {
	store, clock := newTestStore(10*time.Millisecond, 1<<20)
	if _, err := store.Put("a.pdf", []byte("x")); err != nil {
		t.Fatalf("Put: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		store.RunCleanup(ctx, 5*time.Millisecond)
		close(done)
	}()

	clock.Advance(time.Hour)
	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunCleanup did not stop when the context ended")
	}
	if store.Len() != 0 {
		t.Errorf("Len = %d, want the expired entry removed", store.Len())
	}
}
