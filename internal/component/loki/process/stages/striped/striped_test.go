package striped

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
)

func TestState(t *testing.T) {
	t.Run("OpUpdate stores a value and passes it to the next Compute", func(t *testing.T) {
		s := New[string](0)

		tx := s.Begin()
		tx.Compute(1, func(v string, ok bool) (string, ComputeOp) {
			require.False(t, ok)
			require.Equal(t, "", v)
			return "a", OpUpdate
		})
		require.Equal(t, 1, int(s.size.Load()))

		tx.Compute(1, func(v string, ok bool) (string, ComputeOp) {
			require.True(t, ok)
			require.Equal(t, "a", v)
			return v + "b", OpUpdate
		})
		require.Equal(t, 1, int(s.size.Load()), "replacing a value must not grow the size")
		tx.Commit()

		require.Equal(t, []string{"ab"}, s.FlushAll())
	})

	t.Run("OpDelete removes a value", func(t *testing.T) {
		s := New[string](0)

		tx := s.Begin()
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "a", OpUpdate })
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "", OpDelete })
		require.Equal(t, 0, int(s.size.Load()))

		tx.Compute(1, func(v string, ok bool) (string, ComputeOp) {
			require.False(t, ok)
			return "", OpDelete
		})
		require.Equal(t, 0, int(s.size.Load()), "removing a stream that is not held must not change the size")
		tx.Commit()
	})

	t.Run("OpCancel leaves a stream as it is", func(t *testing.T) {
		s := New[string](0)

		tx := s.Begin()
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "", OpCancel })
		require.Equal(t, 0, int(s.size.Load()), "cancelling on a stream that is not held must not store anything")

		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "a", OpUpdate })
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "b", OpCancel })
		require.Equal(t, 1, int(s.size.Load()))
		tx.Commit()

		require.Equal(t, []string{"a"}, s.FlushAll())
	})

	t.Run("streams keep independent state", func(t *testing.T) {
		s := New[string](0)

		// 1 and 1+stripeCount share a stripe, 2 is in another one.
		tx := s.Begin()
		for _, fp := range []model.Fingerprint{1, 1 + stripeCount, 2} {
			tx.Compute(fp, func(string, bool) (string, ComputeOp) { return fmt.Sprintf("fp-%d", fp), OpUpdate })
		}
		require.Equal(t, 3, int(s.size.Load()))

		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "", OpDelete })
		require.Equal(t, 2, int(s.size.Load()))
		tx.Commit()

		require.ElementsMatch(t, []string{fmt.Sprintf("fp-%d", 1+stripeCount), "fp-2"}, s.FlushAll())
	})

	t.Run("FlushAll removes every stream", func(t *testing.T) {
		s := New[string](0)

		tx := s.Begin()
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "one", OpUpdate })
		tx.Compute(2, func(string, bool) (string, ComputeOp) { return "two", OpUpdate })
		tx.Commit()

		require.ElementsMatch(t, []string{"one", "two"}, s.FlushAll())
		require.Equal(t, 0, int(s.size.Load()))
		require.Empty(t, s.FlushAll())
	})

	t.Run("FlushIfAtLeast below n keeps every stream", func(t *testing.T) {
		s := New[string](0)

		tx := s.Begin()
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "one", OpUpdate })
		tx.Compute(2, func(string, bool) (string, ComputeOp) { return "two", OpUpdate })
		tx.Commit()

		require.Nil(t, s.FlushIfAtLeast(3))
		require.Equal(t, 2, int(s.size.Load()))

		require.ElementsMatch(t, []string{"one", "two"}, s.FlushIfAtLeast(2))
		require.Equal(t, 0, int(s.size.Load()))
	})

	t.Run("FlushIf removes only the streams fn matches", func(t *testing.T) {
		s := New[string](0)

		// 1 and 1+stripeCount share a stripe, 2 is in another one.
		tx := s.Begin()
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "flush", OpUpdate })
		tx.Compute(1+stripeCount, func(string, bool) (string, ComputeOp) { return "keep", OpUpdate })
		tx.Compute(2, func(string, bool) (string, ComputeOp) { return "flush", OpUpdate })
		tx.Commit()

		require.ElementsMatch(t, []string{"flush", "flush"}, s.FlushIf(func(v string) bool { return v == "flush" }))
		require.Equal(t, 1, int(s.size.Load()))

		require.Empty(t, s.FlushIf(func(v string) bool { return v == "flush" }))
		require.Equal(t, []string{"keep"}, s.FlushAll())
	})
}

func TestTx(t *testing.T) {
	t.Run("Rollback restores what streams held before the Tx", func(t *testing.T) {
		s := New[string](0)

		setup := s.Begin()
		setup.Compute(1, func(string, bool) (string, ComputeOp) { return "updated", OpUpdate })
		setup.Compute(2, func(string, bool) (string, ComputeOp) { return "deleted", OpUpdate })
		setup.Commit()

		tx := s.Begin()
		tx.Compute(1, func(v string, _ bool) (string, ComputeOp) { return v + " a", OpUpdate })
		tx.Compute(1, func(v string, _ bool) (string, ComputeOp) { return v + " b", OpUpdate })
		tx.Compute(2, func(string, bool) (string, ComputeOp) { return "", OpDelete })
		tx.Compute(3, func(string, bool) (string, ComputeOp) { return "added", OpUpdate })
		tx.Rollback()

		require.Equal(t, 2, int(s.size.Load()))
		require.ElementsMatch(t, []string{"updated", "deleted"}, s.FlushAll())
	})

	t.Run("Commit after Rollback does nothing", func(t *testing.T) {
		s := New[string](0)

		tx := s.Begin()
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "a", OpUpdate })
		tx.Rollback()
		tx.Commit()

		require.Equal(t, 0, int(s.size.Load()))
		require.Empty(t, s.FlushAll())
	})

	t.Run("flushes skip streams changed by a Tx in progress", func(t *testing.T) {
		s := New[string](0)

		setup := s.Begin()
		setup.Compute(1, func(string, bool) (string, ComputeOp) { return "held", OpUpdate })
		setup.Compute(2, func(string, bool) (string, ComputeOp) { return "free", OpUpdate })
		setup.Commit()

		tx := s.Begin()
		tx.Compute(1, func(v string, _ bool) (string, ComputeOp) { return v + " changed", OpUpdate })
		tx.Compute(3, func(string, bool) (string, ComputeOp) { return "added", OpUpdate })

		require.Equal(t, []string{"free"}, s.FlushIfAtLeast(1))
		require.Empty(t, s.FlushIf(func(string) bool { return true }))

		tx.Rollback()

		require.Equal(t, []string{"held"}, s.FlushIf(func(string) bool { return true }))
		require.Equal(t, 0, int(s.size.Load()))
	})

	t.Run("Commit lets flushes take the streams again", func(t *testing.T) {
		s := New[string](0)

		tx := s.Begin()
		tx.Compute(1, func(string, bool) (string, ComputeOp) { return "a", OpUpdate })
		require.Empty(t, s.FlushIf(func(string) bool { return true }))
		tx.Commit()

		require.Equal(t, []string{"a"}, s.FlushIf(func(string) bool { return true }))
	})

	t.Run("a stream stays marked until every Tx that changed it has ended", func(t *testing.T) {
		s := New[string](0)

		first := s.Begin()
		first.Compute(1, func(string, bool) (string, ComputeOp) { return "a", OpUpdate })

		second := s.Begin()
		second.Compute(1, func(v string, _ bool) (string, ComputeOp) { return v + "b", OpUpdate })

		first.Commit()
		require.Empty(t, s.FlushIf(func(string) bool { return true }))

		second.Commit()
		require.Equal(t, []string{"ab"}, s.FlushIf(func(string) bool { return true }))
	})
}

func TestStateConcurrent(t *testing.T) {
	t.Run("workers do not mix up each others streams", func(t *testing.T) {
		const (
			workers    = 8
			parts      = 5
			iterations = 10
		)

		s := New[string](0)

		var (
			mut       sync.Mutex
			completed []string
		)

		var wg sync.WaitGroup
		for w := range workers {
			wg.Go(func() {
				fp := model.Fingerprint(w)
				for i := range iterations {
					tx := s.Begin()
					for p := range parts {
						tx.Compute(fp, func(v string, _ bool) (string, ComputeOp) {
							return v + fmt.Sprintf("w%d-i%d-p%d ", w, i, p), OpUpdate
						})
					}

					var got string
					tx.Compute(fp, func(v string, _ bool) (string, ComputeOp) {
						got = v
						return "", OpDelete
					})
					tx.Commit()

					mut.Lock()
					completed = append(completed, got)
					mut.Unlock()
				}
			})
		}
		wg.Wait()

		want := make([]string, 0, workers*iterations)
		for w := range workers {
			for i := range iterations {
				var sb strings.Builder
				for p := range parts {
					fmt.Fprintf(&sb, "w%d-i%d-p%d ", w, i, p)
				}
				want = append(want, sb.String())
			}
		}

		require.ElementsMatch(t, want, completed)
		require.Equal(t, 0, int(s.size.Load()))
	})

	t.Run("every value comes out of a flush exactly once", func(t *testing.T) {
		const (
			workers          = 8
			streamsPerWorker = 8
			total            = workers * streamsPerWorker
		)

		s := New[string](0)

		var (
			mut     sync.Mutex
			flushed []string
		)

		var wg sync.WaitGroup
		for w := range workers {
			wg.Go(func() {
				for st := range streamsPerWorker {
					out := s.FlushIfAtLeast(4)

					mut.Lock()
					flushed = append(flushed, out...)
					mut.Unlock()

					fp := model.Fingerprint(w*streamsPerWorker + st)
					tx := s.Begin()
					tx.Compute(fp, func(string, bool) (string, ComputeOp) {
						return fmt.Sprintf("w%d-s%d", w, st), OpUpdate
					})
					tx.Commit()
				}
			})
		}
		wg.Wait()

		flushed = append(flushed, s.FlushAll()...)

		want := make([]string, 0, total)
		for w := range workers {
			for st := range streamsPerWorker {
				want = append(want, fmt.Sprintf("w%d-s%d", w, st))
			}
		}

		require.ElementsMatch(t, want, flushed)
		require.Equal(t, 0, int(s.size.Load()))
	})
}
