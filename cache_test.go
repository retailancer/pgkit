package pgkit

import (
	"testing"
	"time"
)

func TestColumnCacheGetPut(t *testing.T) {
	c := newColumnCache(5*time.Minute, 100)
	now := time.Now()
	c.now = func() time.Time { return now }

	if _, ok := c.get("public.users"); ok {
		t.Fatal("expected miss on empty cache")
	}

	c.put("public.users", []string{"id", "name"})

	cols, ok := c.get("public.users")
	if !ok {
		t.Fatal("expected hit after put")
	}
	if len(cols) != 2 || cols[0] != "id" || cols[1] != "name" {
		t.Errorf("unexpected columns: %v", cols)
	}
}

func TestColumnCacheKeysAreSchemaQualified(t *testing.T) {
	c := newColumnCache(time.Minute, 100)

	c.put("public.users", []string{"id"})
	c.put("tenant.users", []string{"id", "tenant_col"})

	pub, _ := c.get("public.users")
	ten, _ := c.get("tenant.users")

	if len(pub) != 1 {
		t.Errorf("public.users leaked columns: %v", pub)
	}
	if len(ten) != 2 {
		t.Errorf("tenant.users leaked columns: %v", ten)
	}
}

func TestColumnCacheTTLExpiry(t *testing.T) {
	c := newColumnCache(time.Minute, 100)
	now := time.Now()
	c.now = func() time.Time { return now }

	c.put("public.users", []string{"id"})
	if _, ok := c.get("public.users"); !ok {
		t.Fatal("expected hit before TTL expiry")
	}

	// Advance past the TTL.
	now = now.Add(2 * time.Minute)
	if _, ok := c.get("public.users"); ok {
		t.Error("expected miss after TTL expiry")
	}
}

func TestColumnCacheDisabledWithNegativeTTL(t *testing.T) {
	c := newColumnCache(-1, 100)

	c.put("public.users", []string{"id"})
	if _, ok := c.get("public.users"); ok {
		t.Error("expected miss when caching is disabled")
	}
}

func TestColumnCacheEvictsOldestWhenFull(t *testing.T) {
	c := newColumnCache(time.Hour, 2)
	now := time.Now()
	c.now = func() time.Time { return now }

	c.put("public.a", []string{"id"})
	now = now.Add(time.Second)
	c.put("public.b", []string{"id"})
	now = now.Add(time.Second)
	c.put("public.c", []string{"id"})

	if _, ok := c.get("public.a"); ok {
		t.Error("expected oldest entry to be evicted")
	}
	if _, ok := c.get("public.b"); !ok {
		t.Error("expected middle entry to survive")
	}
	if _, ok := c.get("public.c"); !ok {
		t.Error("expected newest entry to survive")
	}

	c.mu.RLock()
	n := len(c.entries)
	c.mu.RUnlock()
	if n != 2 {
		t.Errorf("cache size = %d, want 2", n)
	}
}

func TestColumnCacheInvalidate(t *testing.T) {
	c := newColumnCache(time.Hour, 100)

	c.put("public.users", []string{"id"})
	c.put("public.orders", []string{"id"})

	c.invalidate()

	if _, ok := c.get("public.users"); ok {
		t.Error("expected users entry to be cleared")
	}
	if _, ok := c.get("public.orders"); ok {
		t.Error("expected orders entry to be cleared")
	}
}

func TestColumnCacheZeroTTLNeverExpires(t *testing.T) {
	c := newColumnCache(0, 100)
	now := time.Now()
	c.now = func() time.Time { return now }

	c.put("public.users", []string{"id"})
	now = now.Add(100 * time.Hour)

	if _, ok := c.get("public.users"); !ok {
		t.Error("expected a zero TTL to mean no expiry")
	}
}

func TestShouldSkipCount(t *testing.T) {
	yes, no := true, false

	tests := []struct {
		name     string
		global   bool
		queryVal *bool
		wantSkip bool
	}{
		{name: "default runs count", global: false, queryVal: nil, wantSkip: false},
		{name: "global skips", global: true, queryVal: nil, wantSkip: true},
		{name: "query overrides global true", global: true, queryVal: &no, wantSkip: false},
		{name: "query overrides global false", global: false, queryVal: &yes, wantSkip: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &DB{opts: Options{SkipCount: tt.global}}
			if got := db.shouldSkipCount(tt.queryVal); got != tt.wantSkip {
				t.Errorf("shouldSkipCount() = %v, want %v", got, tt.wantSkip)
			}
		})
	}
}
