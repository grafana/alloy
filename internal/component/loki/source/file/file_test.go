package file

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alecthomas/units"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokitest"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/syntax"
)

func Test_UnmarshalConfig(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		expected Arguments
	}{
		{
			name: "default",
			config: `
				forward_to = []
				targets = []`,
			expected: Arguments{
				Line: LineConfig{
					MaxSize: 1 * units.MiB,
				},

				FileWatch: FileWatch{
					MinPollFrequency: 250 * time.Millisecond,
					MaxPollFrequency: 250 * time.Millisecond,
				},
				FileMatch: FileMatch{
					Enabled:    false,
					SyncPeriod: 10 * time.Second,
				},
				OnPositionsFileError: OnPositionsFileErrorRestartBeginning,
				ForwardTo:            []loki.LogsReceiver{},
				Targets:              []discovery.Target{},
			},
		},
		{
			name: "file_match",
			config: `
				forward_to = []
				targets = [
					{__path__ = "/tmp/*.log"},
				]
				file_match {
					enabled = true
					sync_period = "14s"
				}`,
			expected: Arguments{
				Line: LineConfig{
					MaxSize: 1 * units.MiB,
				},
				FileWatch: FileWatch{
					MinPollFrequency: 250 * time.Millisecond,
					MaxPollFrequency: 250 * time.Millisecond,
				},
				FileMatch: FileMatch{
					Enabled:    true,
					SyncPeriod: 14 * time.Second,
				},
				OnPositionsFileError: OnPositionsFileErrorRestartBeginning,
				ForwardTo:            []loki.LogsReceiver{},
				Targets: []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"__path__": "/tmp/*.log",
					}),
				},
			},
		},
		{
			name: "file_match quoted path",
			config: `
				forward_to = []
				targets = [
					{"__path__" = "/tmp/*.log"},
				]
				file_match {
					enabled = true
					sync_period = "14s"
				}`,
			expected: Arguments{
				Line: LineConfig{
					MaxSize: 1 * units.MiB,
				},
				FileWatch: FileWatch{
					MinPollFrequency: 250 * time.Millisecond,
					MaxPollFrequency: 250 * time.Millisecond,
				},
				FileMatch: FileMatch{
					Enabled:    true,
					SyncPeriod: 14 * time.Second,
				},
				OnPositionsFileError: OnPositionsFileErrorRestartBeginning,
				ForwardTo:            []loki.LogsReceiver{},
				Targets: []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"__path__": "/tmp/*.log",
					}),
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var args Arguments
			err := syntax.Unmarshal([]byte(tt.config), &args)
			require.NoError(t, err)
			require.Equal(t, tt.expected, args)
		})
	}
}

func TestComponent(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
		// Create file to log to.
		f, err := os.CreateTemp(t.TempDir(), "example")
		require.NoError(t, err)
		defer f.Close()

		recv1, recv2 := env.NewReceiver(t), env.NewReceiver(t)

		env.Run(t, "loki.source.file", Arguments{
			Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
				"__path__": f.Name(),
				"foo":      "bar",
			})},
			ForwardTo: []loki.LogsReceiver{recv1, recv2},
			FileMatch: match,
		})

		_, err = f.Write([]byte("writing some text\n"))
		require.NoError(t, err)

		wantLabelSet := model.LabelSet{
			"filename": model.LabelValue(f.Name()),
			"foo":      "bar",
		}

		entries := recv1.Next(t, 1)
		require.WithinDuration(t, time.Now(), entries[0].Timestamp, 1*time.Second)
		require.Equal(t, "writing some text", entries[0].Line)
		require.Equal(t, wantLabelSet, entries[0].Labels)

		entries = recv2.Next(t, 1)
		require.WithinDuration(t, time.Now(), entries[0].Timestamp, 1*time.Second)
		require.Equal(t, "writing some text", entries[0].Line)
		require.Equal(t, wantLabelSet, entries[0].Labels)
	})
}

func TestComponentStops(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	t.Run("stop while retrying unreadable file", func(t *testing.T) {
		// chmod 000 doesn't stop root from opening a file.
		if os.Geteuid() == 0 {
			t.Skip("skipping test as root, root ignores file permissions")
		}

		runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "app.log")
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				require.NoError(t, err)

				recv := env.NewReceiver(t)
				ctrl, stop := env.Run(t, "loki.source.file", Arguments{
					Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
						"__path__": path,
					})},
					ForwardTo: []loki.LogsReceiver{recv},
					FileWatch: FileWatch{MinPollFrequency: 10 * time.Millisecond, MaxPollFrequency: 50 * time.Millisecond},
					FileMatch: match,
				})

				comp, err := ctrl.GetComponent()
				require.NoError(t, err)
				c := comp.(*Component)

				_, err = f.WriteString("line 1\n")
				require.NoError(t, err)
				recv.Next(t, 1)

				// Rotate to a file that can't be opened, so the tailer keeps retrying to reopen it.
				require.NoError(t, f.Close())
				require.NoError(t, os.Rename(path, path+".1"))
				f = createUnreadable(t, path)
				defer func() { f.Close() }()

				// Fake time only advances while every goroutine is blocked, so the tailer retries meanwhile.
				time.Sleep(time.Second)
				require.Equal(t, float64(1), testutil.ToFloat64(c.metrics.filesActive))

				// stop waits for the component and its tailers to exit, so it only returns once the tailer stopped retrying.
				stop()
				require.Equal(t, float64(0), testutil.ToFloat64(c.metrics.filesActive))
			})
		})
	})
}

func TestUpdateRemoveFileWhileReading(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
		// Create file to log to.
		f, err := os.CreateTemp(t.TempDir(), "example")
		require.NoError(t, err)
		defer f.Close()

		recv := env.NewReceiver(t)

		ctrl, _ := env.Run(t, "loki.source.file", Arguments{
			Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
				"__path__": f.Name(),
				"foo":      "bar",
			})},
			ForwardTo: []loki.LogsReceiver{recv},
			FileMatch: match,
		})

		workerCtx, cancelWorkers := context.WithCancel(t.Context())
		var (
			wg            sync.WaitGroup
			backgroundErr error
		)
		wg.Go(func() {
			for {
				select {
				case <-workerCtx.Done():
					return
				default:
					_, backgroundErr = f.Write([]byte("writing some text\nwriting some text2\n"))
					if backgroundErr != nil {
						return
					}
				}
			}
		})

		time.Sleep(100 * time.Millisecond)

		err = ctrl.Update(Arguments{
			Targets:   []discovery.Target{},
			ForwardTo: []loki.LogsReceiver{recv},
			FileMatch: match,
		})
		require.NoError(t, err)

		time.Sleep(100 * time.Millisecond)

		err = ctrl.Update(Arguments{
			Targets:   []discovery.Target{},
			ForwardTo: []loki.LogsReceiver{recv},
			FileMatch: match,
		})
		require.NoError(t, err)

		cancelWorkers()
		wg.Wait()
		require.NoError(t, backgroundErr)
	})
}

func TestRemoveTarget(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	t.Run("drain file when removed", func(t *testing.T) {
		runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
			synctest.Test(t, func(t *testing.T) {
				f, err := os.CreateTemp(t.TempDir(), "example")
				require.NoError(t, err)

				_, err = f.WriteString("line 1\nline 2\nline 3\nline 4\nline 5\n")
				require.NoError(t, err)
				require.NoError(t, f.Close())

				// The receiver holds back entries until the target is removed.
				recv := env.NewReceiver(t)
				recv.Pause()

				ctrl, _ := env.Run(t, "loki.source.file", Arguments{
					Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
						"__path__": f.Name(),
						"foo":      "bar",
					})},
					ForwardTo: []loki.LogsReceiver{recv},
					FileMatch: match,
				})

				// Wait until the tailer has read the file and is blocked delivering it.
				synctest.Wait()

				require.NoError(t, ctrl.Update(Arguments{
					Targets:   []discovery.Target{},
					ForwardTo: []loki.LogsReceiver{recv},
					FileMatch: match,
				}))

				recv.Resume()

				var lines []string
				for _, entry := range recv.Next(t, 5) {
					lines = append(lines, entry.Line)
				}
				require.Equal(t, []string{"line 1", "line 2", "line 3", "line 4", "line 5"}, lines)
			})
		})
	})

	t.Run("drain lines written since last poll when removed", func(t *testing.T) {
		runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
			synctest.Test(t, func(t *testing.T) {
				f, err := os.CreateTemp(t.TempDir(), "example")
				require.NoError(t, err)
				defer f.Close()

				_, err = f.WriteString("line 1\n")
				require.NoError(t, err)

				recv := env.NewReceiver(t)
				ctrl, _ := env.Run(t, "loki.source.file", Arguments{
					Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
						"__path__": f.Name(),
						"foo":      "bar",
					})},
					ForwardTo: []loki.LogsReceiver{recv},
					FileMatch: match,
				})
				recv.Next(t, 1)

				// Wait until the tailer is idle and waiting for the file to change.
				synctest.Wait()

				// No time passes before the target is removed, so the tailer has not polled these lines.
				_, err = f.WriteString("line 2\nline 3\nline 4")
				require.NoError(t, err)

				require.NoError(t, ctrl.Update(Arguments{
					Targets:   []discovery.Target{},
					ForwardTo: []loki.LogsReceiver{recv},
					FileMatch: match,
				}))

				var lines []string
				for _, entry := range recv.Next(t, 3) {
					lines = append(lines, entry.Line)
				}
				require.Equal(t, []string{"line 2", "line 3", "line 4"}, lines)
			})
		})
	})

	t.Run("does not drain on shutdown", func(t *testing.T) {
		runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
			synctest.Test(t, func(t *testing.T) {
				f, err := os.CreateTemp(t.TempDir(), "example")
				require.NoError(t, err)
				defer f.Close()

				_, err = f.WriteString("line 1\nline 2\n")
				require.NoError(t, err)

				recv := env.NewReceiver(t)
				ctrl, stop := env.Run(t, "loki.source.file", Arguments{
					Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
						"__path__": f.Name(),
						"foo":      "bar",
					})},
					ForwardTo: []loki.LogsReceiver{recv},
					FileMatch: match,
				})
				recv.Next(t, 2)

				// The receiver holds back the next lines, so they are not delivered when the component stops.
				recv.Pause()
				_, err = f.WriteString("line 3\nline 4\nline 5\n")
				require.NoError(t, err)

				// Let the tailer poll the new lines and block delivering them.
				time.Sleep(time.Second)
				synctest.Wait()

				c, err := ctrl.GetComponent()
				require.NoError(t, err)
				posFile := c.(*Component).posFile
				key := model.LabelSet{"foo": "bar"}.String()

				// With pipeline v1 the component accepts one more entry before it blocks, so we compare with the position before stopping.
				before, err := posFile.Get(f.Name(), key)
				require.NoError(t, err)
				require.Greater(t, before, int64(0))

				// Stopping waits for the component to exit, so it would hang if it tried to drain.
				stop()

				after, err := posFile.Get(f.Name(), key)
				require.NoError(t, err)
				require.Equal(t, before, after)
			})
		})
	})

	t.Run("drain rotated file when removed", func(t *testing.T) {
		runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "example")
				require.NoError(t, os.WriteFile(path, []byte("line 1\nline 2\nline 3\nline 4\nline 5\n"), 0o600))

				// The receiver holds back entries so the tailer is blocked delivering when the file is rotated.
				recv := env.NewReceiver(t)
				recv.Pause()

				ctrl, _ := env.Run(t, "loki.source.file", Arguments{
					Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
						"__path__": path,
						"foo":      "bar",
					})},
					ForwardTo: []loki.LogsReceiver{recv},
					FileMatch: match,
				})

				// Wait until the tailer has read the file and is blocked delivering it.
				synctest.Wait()

				// Rotate file.
				require.NoError(t, os.Rename(path, path+".1"))
				require.NoError(t, os.WriteFile(path, []byte("new line\n"), 0o600))

				require.NoError(t, ctrl.Update(Arguments{
					Targets:   []discovery.Target{},
					ForwardTo: []loki.LogsReceiver{recv},
					FileMatch: match,
				}))

				recv.Resume()

				// FIXME: A rotated file is not followed when draining, so "new line" is not delivered.
				// Expect it as the sixth line once the new file is drained as well.
				var lines []string
				for _, entry := range recv.Next(t, 5) {
					lines = append(lines, entry.Line)
				}
				require.Equal(t, []string{"line 1", "line 2", "line 3", "line 4", "line 5"}, lines)
			})
		})
	})

	t.Run("stop retrying unreadable file when removed", func(t *testing.T) {
		// chmod 000 doesn't stop root from opening a file.
		if os.Geteuid() == 0 {
			t.Skip("skipping test as root, root ignores file permissions")
		}

		runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "app.log")
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				require.NoError(t, err)

				recv := env.NewReceiver(t)
				ctrl, _ := env.Run(t, "loki.source.file", Arguments{
					Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
						"__path__": path,
					})},
					ForwardTo: []loki.LogsReceiver{recv},
					FileWatch: FileWatch{MinPollFrequency: 10 * time.Millisecond, MaxPollFrequency: 50 * time.Millisecond},
					FileMatch: match,
				})

				comp, err := ctrl.GetComponent()
				require.NoError(t, err)
				c := comp.(*Component)

				_, err = f.WriteString("line 1\n")
				require.NoError(t, err)
				recv.Next(t, 1)

				// Rotate to a file that can't be opened, so the tailer keeps retrying to reopen it.
				require.NoError(t, f.Close())
				require.NoError(t, os.Rename(path, path+".1"))
				f = createUnreadable(t, path)
				defer func() { f.Close() }()

				// Fake time only advances while every goroutine is blocked, so the tailer retries meanwhile.
				time.Sleep(time.Second)
				require.Equal(t, float64(1), testutil.ToFloat64(c.metrics.filesActive))

				require.NoError(t, ctrl.Update(Arguments{
					Targets:   []discovery.Target{},
					ForwardTo: []loki.LogsReceiver{recv},
					FileWatch: FileWatch{MinPollFrequency: 10 * time.Millisecond, MaxPollFrequency: 50 * time.Millisecond},
					FileMatch: match,
				}))

				// The tailer stops retrying and exits once its target is removed.
				time.Sleep(time.Second)
				require.Equal(t, float64(0), testutil.ToFloat64(c.metrics.filesActive))
			})
		})
	})
}

func TestFileWatch(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
		synctest.Test(t, func(t *testing.T) {
			// Create file to log to.
			f, err := os.CreateTemp(t.TempDir(), "example")
			require.NoError(t, err)
			defer f.Close()

			recv := env.NewReceiver(t)

			env.Run(t, "loki.source.file", Arguments{
				Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
					"__path__": f.Name(),
					"foo":      "bar",
				})},
				ForwardTo: []loki.LogsReceiver{recv},
				FileWatch: FileWatch{
					MinPollFrequency: time.Millisecond * 500,
					MaxPollFrequency: time.Millisecond * 500,
				},
				FileMatch: match,
			})

			// Sleep for 600ms to miss the first poll, the next poll should be MaxPollFrequency later.
			time.Sleep(time.Millisecond * 600)
			_, err = f.Write([]byte("writing some text\n"))
			require.NoError(t, err)

			entries := recv.Next(t, 1)
			require.Equal(t, "writing some text", entries[0].Line)
		})
	})
}

// Test that updating the component does not leak goroutines.
func TestUpdate_NoLeak(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
		// Create file to tail.
		f, err := os.CreateTemp(t.TempDir(), "example")
		require.NoError(t, err)
		defer f.Close()

		args := Arguments{
			Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
				"__path__": f.Name(),
				"foo":      "bar",
			})},
			ForwardTo: []loki.LogsReceiver{},
			FileMatch: match,
		}

		ctrl, _ := env.Run(t, "loki.source.file", args)

		// Update a bunch of times to ensure that no goroutines get leaked between
		// updates.
		for range 10 {
			err := ctrl.Update(args)
			require.NoError(t, err)
		}
	})
}

func TestIgnoreOlderThanStopsExistingSources(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
		dir := t.TempDir()
		recent := filepath.Join(dir, "recent.log")
		old := filepath.Join(dir, "old.log")
		require.NoError(t, os.WriteFile(recent, []byte("recent\n"), 0o644))
		require.NoError(t, os.WriteFile(old, []byte("old\n"), 0o644))

		oldTime := time.Now().Add(-2 * time.Hour)
		require.NoError(t, os.Chtimes(old, oldTime, oldTime))

		recv := env.NewReceiver(t)
		ctrl, _ := env.Run(t, "loki.source.file", Arguments{
			Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
				"__path__": filepath.Join(dir, "*.log"),
			})},
			ForwardTo: []loki.LogsReceiver{recv},
			FileMatch: FileMatch{
				Enabled:         true,
				SyncPeriod:      20 * time.Millisecond,
				IgnoreOlderThan: time.Hour,
			},
		})

		comp, err := ctrl.GetComponent()
		require.NoError(t, err)
		c := comp.(*Component)

		// Only the recent file is tailed; the old file is filtered out.
		require.Eventually(t, func() bool {
			return testutil.ToFloat64(c.metrics.filesActive) == 1
		}, 5*time.Second, 10*time.Millisecond)

		// Age out the remaining file. The next sync must stop its source.
		require.NoError(t, os.Chtimes(recent, oldTime, oldTime))

		require.Eventually(t, func() bool {
			return testutil.ToFloat64(c.metrics.filesActive) == 0
		}, 5*time.Second, 10*time.Millisecond)
	})
}

func TestTwoTargets(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
		dataPath := t.TempDir()

		f, err := os.CreateTemp(dataPath, "example")
		require.NoError(t, err)
		f2, err := os.CreateTemp(dataPath, "example2")
		require.NoError(t, err)
		defer f.Close()
		defer f2.Close()

		recv := env.NewReceiver(t)
		args := Arguments{
			Targets: []discovery.Target{
				discovery.NewTargetFromMap(map[string]string{"__path__": f.Name(), "foo": "bar"}),
				discovery.NewTargetFromMap(map[string]string{"__path__": f2.Name(), "foo": "bar2"}),
			},
			ForwardTo: []loki.LogsReceiver{recv},
			FileMatch: match,
		}

		_, stop := env.Run(t, "loki.source.file", args, func(o component.Options) component.Options {
			// Use a data path the test can inspect after the component stopped.
			o.DataPath = dataPath
			return o
		})

		_, err = f.Write([]byte("text\n"))
		require.NoError(t, err)

		_, err = f2.Write([]byte("text2\n"))
		require.NoError(t, err)

		// The files are tailed independently, so the order of the lines is not fixed.
		entries := recv.Next(t, 2)
		require.WithinDuration(t, time.Now(), entries[0].Timestamp, 1*time.Second)
		require.WithinDuration(t, time.Now(), entries[1].Timestamp, 1*time.Second)
		require.ElementsMatch(t, []string{"text", "text2"}, []string{entries[0].Line, entries[1].Line})
		stop()
		require.FileExists(t, filepath.Join(dataPath, "positions.yml"))
	})
}

func TestEncoding(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	expectedLines := []string{
		"2025-03-11 11:11:02.58 Server      Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) ",
		"	Sep 24 2019 13:48:23 ",
		"	Copyright (C) 2019 Microsoft Corporation",
		"	Enterprise Edition (64-bit) on Windows Server 2022 Standard 10.0 <X64> (Build 20348: ) (Hypervisor)",
		"",
		"2025-03-11 11:11:02.71 Server      UTC adjustment: 1:00",
		"2025-03-11 11:11:02.71 Server      (c) Microsoft Corporation.",
		"2025-03-11 11:11:02.72 Server      All rights reserved.",
		"2025-03-11 11:11:02.72 Server      Server process ID is 4708.",
	}

	encodingCases := []struct {
		name     string
		filename string
		encoding string
	}{
		{"CRLF default encoding", "/CRLF/UTF-8.txt", ""},
		{"CRLF UTF-8", "/CRLF/UTF-8.txt", "UTF-8"},
		{"CRLF UTF-16", "/CRLF/UTF-16.txt", "UTF-16"},
		{"CRLF UTF-16 LE", "/CRLF/UTF-16_LE.txt", "UTF-16LE"},
		{"CRLF UTF-16 BE", "/CRLF/UTF-16_BE.txt", "UTF-16BE"},
		{"CRLF UTF-16 LE with BOM", "/CRLF/UTF-16_LE_BOM.txt", "UTF-16"},
		{"CRLF UTF-16 BE with BOM", "/CRLF/UTF-16_BE_BOM.txt", "UTF-16"},
		{"LF default encoding", "/LF/UTF-8.txt", ""},
		{"LF UTF-8", "/LF/UTF-8.txt", "UTF-8"},
		{"LF UTF-16", "/LF/UTF-16.txt", "UTF-16"},
		{"LF UTF-16 LE", "/LF/UTF-16_LE.txt", "UTF-16LE"},
		{"LF UTF-16 BE", "/LF/UTF-16_BE.txt", "UTF-16BE"},
		{"LF UTF-16 LE with BOM", "/LF/UTF-16_LE_BOM.txt", "UTF-16"},
		{"LF UTF-16 BE with BOM", "/LF/UTF-16_BE_BOM.txt", "UTF-16"},
	}

	// Each fixture is stored uncompressed and once per supported
	// decompression format, with the format as its file extension.
	compressionFormats := []CompressionFormat{"", "gz", "z", "bz2"}

	type testCase struct {
		name                string
		filename            string
		encoding            string
		decompressionConfig DecompressionConfig
	}
	var testCases []testCase
	for _, format := range compressionFormats {
		for _, ec := range encodingCases {
			tc := testCase{name: ec.name, filename: ec.filename, encoding: ec.encoding}
			if format != "" {
				tc.name += " (" + string(format) + ")"
				tc.filename += "." + string(format)
				tc.decompressionConfig = DecompressionConfig{Enabled: true, Format: format}
			}
			testCases = append(testCases, tc)
		}
	}

	runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				dataPath := t.TempDir()

				filePath, err := filepath.Abs(filepath.Join("testdata", "encoding", tc.filename))
				require.NoError(t, err)

				// Verify the test data file exists
				_, err = os.Stat(filePath)
				require.NoError(t, err, fmt.Sprintf("%s test file should exist in testdata/encoding/", tc.filename))

				recv := env.NewReceiver(t)
				args := Arguments{
					Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
						"__path__": filePath,
						"source":   "sql_errorlog_real",
					})},
					FileMatch:           match,
					Encoding:            tc.encoding,
					DecompressionConfig: tc.decompressionConfig,
					ForwardTo:           []loki.LogsReceiver{recv},
				}

				_, stop := env.Run(t, "loki.source.file", args, func(o component.Options) component.Options {
					// Use a data path the test can inspect after the component stopped.
					o.DataPath = dataPath
					return o
				})

				expectedLabelSet := model.LabelSet{
					"filename": model.LabelValue(filePath),
					"source":   "sql_errorlog_real",
				}

				entries := recv.Next(t, len(expectedLines))

				receivedLines := make([]string, 0, len(entries))
				for _, e := range entries {
					require.WithinDuration(t, time.Now(), e.Timestamp, 1*time.Second)
					require.Equal(t, expectedLabelSet, e.Labels)
					receivedLines = append(receivedLines, e.Line)
				}
				require.Equal(t, expectedLines, receivedLines)

				stop()
				require.FileExists(t, filepath.Join(dataPath, "positions.yml"))
			})
		}
	})
}

func TestDeleteRecreateFile(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	runTests(t, func(t *testing.T, match FileMatch, env lokitest.Env) {
		// Create file to log to.
		dir := t.TempDir()
		f, err := os.Create(filepath.Join(dir, "example"))
		require.NoError(t, err)

		recv := env.NewReceiver(t)

		env.Run(t, "loki.source.file", Arguments{
			Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
				"__path__": f.Name(),
				"foo":      "bar",
			})},
			ForwardTo: []loki.LogsReceiver{recv},
			FileMatch: match,
		})

		_, err = f.Write([]byte("writing some text\n"))
		require.NoError(t, err)

		filename := model.LabelValue(f.Name())
		if match.Enabled {
			filename = model.LabelValue(filepath.Join(dir, "example"))
		}

		wantLabelSet := model.LabelSet{
			"filename": filename,
			"foo":      "bar",
		}

		entries := recv.Next(t, 1)
		require.WithinDuration(t, time.Now(), entries[0].Timestamp, 1*time.Second)
		require.Equal(t, "writing some text", entries[0].Line)
		require.Equal(t, wantLabelSet, entries[0].Labels)

		require.NoError(t, f.Close())
		require.NoError(t, os.Remove(f.Name()))

		// Create a file with the same name. Use eventually because of Windows FS can deny access if this test runs too fast.
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			f, err = os.Create(filepath.Join(dir, "example"))
			assert.NoError(collect, err)
		}, 30*time.Second, 100*time.Millisecond)

		defer os.Remove(f.Name())
		defer f.Close()

		_, err = f.Write([]byte("writing some new text\n"))
		require.NoError(t, err)

		// With file match enabled the recreated file may only be picked up on the next sync tick,
		// so wait longer than SyncPeriod.
		entries = recv.NextWithin(t, 1, 2*match.SyncPeriod)
		require.WithinDuration(t, time.Now(), entries[0].Timestamp, 1*time.Second)
		require.Equal(t, "writing some new text", entries[0].Line)
		require.Equal(t, wantLabelSet, entries[0].Labels)
	})
}

func runTests(t *testing.T, run func(t *testing.T, match FileMatch, env lokitest.Env)) {
	t.Helper()

	for _, m := range []FileMatch{{Enabled: false, SyncPeriod: 10 * time.Second}, {Enabled: true, SyncPeriod: 10 * time.Second}} {
		t.Run(fmt.Sprintf("file match %t", m.Enabled), func(t *testing.T) {
			lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
				run(t, m, env)
			})
		})
	}
}

func TestComponentV2(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	lokitest.TestV2(t, func(t *testing.T, env lokitest.Env) {
		// newFile creates a file with three lines, 21 bytes in total.
		newFile := func(t *testing.T) *os.File {
			f, err := os.CreateTemp(t.TempDir(), "example")
			require.NoError(t, err)

			_, err = f.WriteString("line 1\nline 2\nline 3\n")
			require.NoError(t, err)
			return f
		}

		args := func(path string, to ...loki.LogsReceiver) Arguments {
			return Arguments{
				Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
					"__path__": path,
					"foo":      "bar",
				})},
				ForwardTo: to,
				FileMatch: FileMatch{Enabled: false, SyncPeriod: 10 * time.Second},
			}
		}

		// position returns the offset the component has recorded for path.
		position := func(t *testing.T, ctrl *componenttest.Controller, path string) int64 {
			c, err := ctrl.GetComponent()
			require.NoError(t, err)

			offset, err := c.(*Component).posFile.Get(path, model.LabelSet{"foo": "bar"}.String())
			require.NoError(t, err)
			return offset
		}

		t.Run("retries entries until forward_to is updated", func(t *testing.T) {
			f := newFile(t)
			defer f.Close()

			stopped := env.NewReceiver(t)
			stopped.Stop()

			ctrl, stop := env.Run(t, "loki.source.file", args(f.Name(), stopped))

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				require.GreaterOrEqual(c, stopped.ConsumeCalls(), 2)
			}, 5*time.Second, 10*time.Millisecond)

			require.Equal(t, int64(0), position(t, ctrl, f.Name()))

			running := env.NewReceiver(t)
			require.NoError(t, ctrl.Update(args(f.Name(), running)))

			entries := running.Next(t, 3)
			require.Equal(t, "line 1", entries[0].Line)
			require.Equal(t, "line 2", entries[1].Line)
			require.Equal(t, "line 3", entries[2].Line)
			require.Empty(t, stopped.Entries())

			stop()
			require.Equal(t, int64(21), position(t, ctrl, f.Name()))
		})

		t.Run("does not lose entries when stopped while retrying", func(t *testing.T) {
			f := newFile(t)
			defer f.Close()

			// Share the data path so the second run reads the positions the first one saved.
			dataPath := t.TempDir()
			withDataPath := func(o component.Options) component.Options {
				o.DataPath = dataPath
				return o
			}

			stopped := env.NewReceiver(t)
			stopped.Stop()

			ctrl, stop := env.Run(t, "loki.source.file", args(f.Name(), stopped), withDataPath)

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				require.GreaterOrEqual(c, stopped.ConsumeCalls(), 2)
			}, 5*time.Second, 10*time.Millisecond)

			stop()
			require.Empty(t, stopped.Entries())
			require.Equal(t, int64(0), position(t, ctrl, f.Name()))

			running := env.NewReceiver(t)
			ctrl, stop = env.Run(t, "loki.source.file", args(f.Name(), running), withDataPath)

			entries := running.Next(t, 3)
			require.Equal(t, "line 1", entries[0].Line)
			require.Equal(t, "line 2", entries[1].Line)
			require.Equal(t, "line 3", entries[2].Line)

			stop()
			require.Equal(t, int64(21), position(t, ctrl, f.Name()))
		})

		t.Run("keeps delivering to a healthy consumer while another is stopped", func(t *testing.T) {
			f := newFile(t)
			defer f.Close()

			healthy, stopped := env.NewReceiver(t), env.NewReceiver(t)
			stopped.Stop()

			ctrl, stop := env.Run(t, "loki.source.file", args(f.Name(), healthy, stopped))

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				require.GreaterOrEqual(c, stopped.ConsumeCalls(), 2)
			}, 5*time.Second, 10*time.Millisecond)

			require.NoError(t, ctrl.Update(args(f.Name(), healthy)))

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				require.Equal(c, int64(21), position(t, ctrl, f.Name()))
			}, 5*time.Second, 10*time.Millisecond)

			// The lines are sent as one batch, so the healthy consumer gets the whole batch again on every retry.
			entries := healthy.Entries()
			require.GreaterOrEqual(t, len(entries), 6)
			require.Equal(t, "line 1", entries[0].Line)
			require.Equal(t, "line 2", entries[1].Line)
			require.Equal(t, "line 3", entries[2].Line)
			require.Equal(t, "line 1", entries[len(entries)-3].Line)
			require.Equal(t, "line 2", entries[len(entries)-2].Line)
			require.Equal(t, "line 3", entries[len(entries)-1].Line)
			require.Empty(t, stopped.Entries())

			stop()
			require.Equal(t, int64(21), position(t, ctrl, f.Name()))
		})

		t.Run("drops an entry on an unexpected error without retrying", func(t *testing.T) {
			f := newFile(t)
			defer f.Close()

			recv := env.NewReceiver(t)

			ctrl, stop := env.Run(t, "loki.source.file", args(f.Name(), recv))

			entries := recv.Next(t, 3)
			require.Equal(t, "line 1", entries[0].Line)
			require.Equal(t, "line 2", entries[1].Line)
			require.Equal(t, "line 3", entries[2].Line)

			recv.FailNext(errors.New("unexpected"))
			_, err := f.WriteString("line 4\n")
			require.NoError(t, err)

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				require.Equal(c, 2, recv.ConsumeCalls())
			}, 5*time.Second, 10*time.Millisecond)

			// Line 4 was dropped and is the last line, so the position only includes it if the
			// tailer moved past it, otherwise it would stay at 21.
			stop()
			require.Equal(t, int64(28), position(t, ctrl, f.Name()))
			require.Len(t, recv.Entries(), 3)
		})

		t.Run("tails static target created after start", func(t *testing.T) {
			dir := t.TempDir()
			readyPath := filepath.Join(dir, "ready.log")
			delayedPath := filepath.Join(dir, "delayed.log")
			neverCreatedPath := filepath.Join(dir, "never.log")
			require.NoError(t, os.WriteFile(readyPath, []byte("hello before start\n"), 0o600))

			recv := env.NewReceiver(t)
			cfg := args(readyPath, recv)
			cfg.FileMatch = FileMatch{Enabled: false, SyncPeriod: time.Hour}
			cfg.Targets = append(cfg.Targets,
				discovery.NewTargetFromMap(map[string]string{
					"__path__": delayedPath,
					"foo":      "bar",
				}),
				discovery.NewTargetFromMap(map[string]string{
					"__path__": neverCreatedPath,
					"foo":      "bar",
				}),
			)

			_, stop := env.Run(t, "loki.source.file", cfg)
			defer stop()

			entries := recv.NextWithin(t, 1, 5*time.Second)
			require.Equal(t, "hello before start", entries[0].Line)

			require.NoError(t, os.WriteFile(delayedPath, []byte("hello after start\n"), 0o600))

			entries = recv.NextWithin(t, 1, 5*time.Second)
			require.Equal(t, "hello after start", entries[0].Line)
		})
	})
}

func TestUnreadableFile(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	// chmod 000 doesn't stop root from opening a file.
	if os.Geteuid() == 0 {
		t.Skip("skipping test as root, root ignores file permissions")
	}

	type testCase struct {
		name string
		// skip is the reason to skip the test, on skipOS only if it is set.
		skip   string
		skipOS string
		// setup creates the file before the component starts and returns it for writing.
		setup func(t *testing.T, path string) *os.File
		// fail makes the file unreadable while it is tailed and returns the file to write to.
		fail func(t *testing.T, f *os.File, path string) *os.File
		// restore makes the file readable again and returns the file to write to.
		restore func(t *testing.T, f *os.File, path string) *os.File
		// wantFromStart and wantFromEnd are the lines expected with tail_from_end false and true.
		wantFromStart []string
		wantFromEnd   []string
	}

	tests := []testCase{
		{
			name: "renamed to unreadable file",
			setup: func(t *testing.T, path string) *os.File {
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				require.NoError(t, err)
				return f
			},
			fail: func(t *testing.T, f *os.File, path string) *os.File {
				require.NoError(t, f.Close())
				require.NoError(t, os.Rename(path, path+".1"))
				return createUnreadable(t, path)
			},
			restore:       makeReadable,
			wantFromStart: []string{"before", "during", "after"},
			wantFromEnd:   []string{"before", "during", "after"},
		},
		{
			name:   "directory access lost",
			skip:   "os.Chmod cannot revoke directory access",
			skipOS: "windows",
			setup: func(t *testing.T, path string) *os.File {
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				require.NoError(t, err)
				return f
			},
			fail: func(t *testing.T, f *os.File, path string) *os.File {
				dir := filepath.Dir(path)
				require.NoError(t, os.Chmod(dir, 0o000))
				t.Cleanup(func() { os.Chmod(dir, 0o755) })
				return f
			},
			restore: func(t *testing.T, f *os.File, path string) *os.File {
				require.NoError(t, os.Chmod(filepath.Dir(path), 0o755))
				return f
			},
			wantFromStart: []string{"before", "during", "after"},
			wantFromEnd:   []string{"before", "during", "after"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.skip != "" && (tt.skipOS == "" || tt.skipOS == runtime.GOOS) {
				t.Skip(tt.skip)
			}

			runTailFromEndTests(t, func(t *testing.T, env lokitest.Env, tailFromEnd bool) {
				want := tt.wantFromStart
				if tailFromEnd {
					want = tt.wantFromEnd
				}

				path := filepath.Join(t.TempDir(), "app.log")
				f := tt.setup(t, path)
				defer func() { f.Close() }()

				recv := env.NewReceiver(t)
				env.Run(t, "loki.source.file", Arguments{
					Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
						"__path__": path,
					})},
					TailFromEnd: tailFromEnd,
					ForwardTo:   []loki.LogsReceiver{recv},
					FileWatch:   FileWatch{MinPollFrequency: 10 * time.Millisecond, MaxPollFrequency: 50 * time.Millisecond},
					FileMatch:   FileMatch{Enabled: false, SyncPeriod: 10 * time.Second},
				})

				// Fake time only advances while every goroutine is blocked, so each sleep
				// lets the tailer poll and act on the previous step.
				time.Sleep(time.Second)

				_, err := f.WriteString("before\n")
				require.NoError(t, err)
				time.Sleep(time.Second)

				f = tt.fail(t, f, path)
				_, err = f.WriteString("during\n")
				require.NoError(t, err)
				time.Sleep(time.Second)

				f = tt.restore(t, f, path)
				time.Sleep(time.Second)

				_, err = f.WriteString("after\n")
				require.NoError(t, err)
				time.Sleep(time.Second)

				var lines []string
				for _, entry := range recv.Entries() {
					lines = append(lines, entry.Line)
				}
				require.Equal(t, want, lines)
			})
		})
	}
}

func TestRestart(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	type testCase struct {
		name string
		// skip is the reason to skip the test.
		skip string
		// initial is the file content before the first run.
		initial string
		// wantFirst is the lines expected from the first run with tail_from_end disabled.
		// With it enabled the first run reads nothing.
		wantFirst []string
		// whileStopped changes the file between the two runs and returns the file to write to.
		whileStopped func(t *testing.T, f *os.File, path string) *os.File
		// want is the lines expected from the second run.
		want []string
	}

	tests := []testCase{
		{
			name:    "empty file appended",
			initial: "",
			whileStopped: func(t *testing.T, f *os.File, path string) *os.File {
				_, err := f.WriteString("while stopped\n")
				require.NoError(t, err)
				return f
			},
			want: []string{"while stopped", "after"},
		},
		{
			name:      "appended",
			initial:   "old line\n",
			wantFirst: []string{"old line"},
			whileStopped: func(t *testing.T, f *os.File, path string) *os.File {
				_, err := f.WriteString("while stopped\n")
				require.NoError(t, err)
				return f
			},
			want: []string{"while stopped", "after"},
		},
		{
			name:      "partial line completed",
			initial:   "old line\npar",
			wantFirst: []string{"old line"},
			whileStopped: func(t *testing.T, f *os.File, path string) *os.File {
				_, err := f.WriteString("tial\n")
				require.NoError(t, err)
				return f
			},
			want: []string{"partial", "after"},
		},
		{
			name:      "truncated to smaller",
			initial:   "old line\n",
			wantFirst: []string{"old line"},
			whileStopped: func(t *testing.T, f *os.File, path string) *os.File {
				require.NoError(t, os.Truncate(path, 0))
				_, err := f.WriteString("new\n")
				require.NoError(t, err)
				return f
			},
			want: []string{"new", "after"},
		},
		{
			name:      "rotated to smaller",
			initial:   "old line\n",
			wantFirst: []string{"old line"},
			whileStopped: func(t *testing.T, f *os.File, path string) *os.File {
				require.NoError(t, f.Close())
				require.NoError(t, os.Rename(path, path+".1"))
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				require.NoError(t, err)
				_, err = f.WriteString("new\n")
				require.NoError(t, err)
				return f
			},
			want: []string{"new", "after"},
		},
		{
			name:      "truncated to larger",
			skip:      "truncation can't be detected on restart once the file is larger than the stored offset, see https://github.com/grafana/alloy/issues/5367",
			initial:   "old line\n",
			wantFirst: []string{"old line"},
			whileStopped: func(t *testing.T, f *os.File, path string) *os.File {
				require.NoError(t, f.Truncate(0))
				_, err := f.WriteString("new line that is longer\n")
				require.NoError(t, err)
				return f
			},
			want: []string{"new line that is longer", "after"},
		},
		{
			name:      "rotated to larger",
			skip:      "a different file at the path can't be detected on restart, see https://github.com/grafana/alloy/issues/5367",
			initial:   "old line\n",
			wantFirst: []string{"old line"},
			whileStopped: func(t *testing.T, f *os.File, path string) *os.File {
				require.NoError(t, f.Close())
				require.NoError(t, os.Rename(path, path+".1"))
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				require.NoError(t, err)
				_, err = f.WriteString("new line that is longer\n")
				require.NoError(t, err)
				return f
			},
			want: []string{"new line that is longer", "after"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.skip != "" {
				t.Skip(tt.skip)
			}

			runTailFromEndTests(t, func(t *testing.T, env lokitest.Env, tailFromEnd bool) {
				wantFirst := tt.wantFirst
				if tailFromEnd {
					wantFirst = nil
				}

				path := filepath.Join(t.TempDir(), "app.log")
				f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				require.NoError(t, err)
				defer func() { f.Close() }()

				_, err = f.WriteString(tt.initial)
				require.NoError(t, err)

				// Share the data path so the second run reads the positions the first one saved.
				dataPath := t.TempDir()
				withDataPath := func(o component.Options) component.Options {
					o.DataPath = dataPath
					return o
				}

				args := func(recv loki.LogsReceiver) Arguments {
					return Arguments{
						Targets: []discovery.Target{discovery.NewTargetFromMap(map[string]string{
							"__path__": path,
						})},
						TailFromEnd: tailFromEnd,
						ForwardTo:   []loki.LogsReceiver{recv},
						FileWatch:   FileWatch{MinPollFrequency: 10 * time.Millisecond, MaxPollFrequency: 50 * time.Millisecond},
						FileMatch:   FileMatch{Enabled: false, SyncPeriod: 10 * time.Second},
					}
				}

				first := env.NewReceiver(t)
				_, stop := env.Run(t, "loki.source.file", args(first), withDataPath)

				// Fake time only advances while every goroutine is blocked, so each sleep
				// lets the tailer poll and act on the previous step.
				time.Sleep(time.Second)
				stop()

				f = tt.whileStopped(t, f, path)

				second := env.NewReceiver(t)
				_, stop = env.Run(t, "loki.source.file", args(second), withDataPath)
				defer stop()
				time.Sleep(time.Second)

				_, err = f.WriteString("after\n")
				require.NoError(t, err)
				time.Sleep(time.Second)

				var firstLines []string
				for _, entry := range first.Entries() {
					firstLines = append(firstLines, entry.Line)
				}
				require.Equal(t, wantFirst, firstLines)

				var secondLines []string
				for _, entry := range second.Entries() {
					secondLines = append(secondLines, entry.Line)
				}
				require.Equal(t, tt.want, secondLines)
			})
		})
	}
}

// runTailFromEndTests runs fn in a synctest bubble once with tail_from_end disabled and once enabled.
func runTailFromEndTests(t *testing.T, fn func(t *testing.T, env lokitest.Env, tailFromEnd bool)) {
	t.Helper()

	for _, tailFromEnd := range []bool{false, true} {
		name := "tail from start"
		if tailFromEnd {
			name = "tail from end"
		}

		t.Run(name, func(t *testing.T) {
			lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
				synctest.Test(t, func(t *testing.T) {
					fn(t, env, tailFromEnd)
				})
			})
		})
	}
}
