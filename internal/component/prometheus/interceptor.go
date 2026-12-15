package prometheus

import (
	"context"
	"fmt"

	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/storage"

	"github.com/grafana/alloy/internal/component/prometheus/appenders/adapter"
)

// Interceptor is a storage.Appendable which invokes callback functions upon
// getting data. Interceptor should not be modified once created. All callback
// fields are optional.
type Interceptor struct {
	onAppend                      func(ref storage.SeriesRef, l labels.Labels, t int64, v float64, next storage.Appender) (storage.SeriesRef, error)
	onAppendExemplar              func(ref storage.SeriesRef, l labels.Labels, e exemplar.Exemplar, next storage.Appender) (storage.SeriesRef, error)
	onUpdateMetadata              func(ref storage.SeriesRef, l labels.Labels, m metadata.Metadata, next storage.Appender) (storage.SeriesRef, error)
	onAppendHistogram             func(ref storage.SeriesRef, l labels.Labels, t int64, h *histogram.Histogram, fh *histogram.FloatHistogram, next storage.Appender) (storage.SeriesRef, error)
	onAppendSTZeroSample          func(ref storage.SeriesRef, l labels.Labels, t, st int64, next storage.Appender) (storage.SeriesRef, error)
	onAppendHistogramSTZeroSample func(ref storage.SeriesRef, l labels.Labels, t, st int64, h *histogram.Histogram, fh *histogram.FloatHistogram, next storage.Appender) (storage.SeriesRef, error)

	// onAppendV2 is the only hook used by AppenderV2.
	onAppendV2 func(ref storage.SeriesRef, l labels.Labels, st, t int64, v float64, h *histogram.Histogram, fh *histogram.FloatHistogram, opts storage.AppendV2Options, next storage.AppenderV2) (storage.SeriesRef, error)
	// onAppendExemplarsV2 is the hook for the standalone AppendExemplars of
	// ExemplarAppenderV2, which writes exemplars without a sample.
	onAppendExemplarsV2 func(ref storage.SeriesRef, l labels.Labels, exemplars []exemplar.Exemplar, next storage.AppenderV2) (storage.SeriesRef, error)

	// next is the next appendable to pass in the chain.
	next storage.AppendableV2

	componentID string
}

var (
	_ storage.Appendable   = (*Interceptor)(nil)
	_ storage.AppendableV2 = (*Interceptor)(nil)
)

// NewInterceptor creates a new Interceptor storage.Appendable. Options can be
// provided to NewInterceptor to install custom hooks for different methods.
func NewInterceptor(next storage.AppendableV2, opts ...InterceptorOption) *Interceptor {
	i := &Interceptor{
		next: next,
	}
	for _, opt := range opts {
		opt(i)
	}
	return i
}

// InterceptorOption is an option argument passed to NewInterceptor.
type InterceptorOption func(*Interceptor)

// WithAppendHook returns an InterceptorOption which hooks into calls to
// Append.
func WithAppendHook(f func(ref storage.SeriesRef, l labels.Labels, t int64, v float64, next storage.Appender) (storage.SeriesRef, error)) InterceptorOption {
	return func(i *Interceptor) {
		i.onAppend = f
	}
}

// WithExemplarHook returns an InterceptorOption which hooks into calls to
// AppendExemplar.
func WithExemplarHook(f func(ref storage.SeriesRef, l labels.Labels, e exemplar.Exemplar, next storage.Appender) (storage.SeriesRef, error)) InterceptorOption {
	return func(i *Interceptor) {
		i.onAppendExemplar = f
	}
}

// WithMetadataHook returns an InterceptorOption which hooks into calls to
// UpdateMetadata.
func WithMetadataHook(f func(ref storage.SeriesRef, l labels.Labels, m metadata.Metadata, next storage.Appender) (storage.SeriesRef, error)) InterceptorOption {
	return func(i *Interceptor) {
		i.onUpdateMetadata = f
	}
}

// WithHistogramHook returns an InterceptorOption which hooks into calls to
// AppendHistogram.
func WithHistogramHook(f func(ref storage.SeriesRef, l labels.Labels, t int64, h *histogram.Histogram, fh *histogram.FloatHistogram, next storage.Appender) (storage.SeriesRef, error)) InterceptorOption {
	return func(i *Interceptor) {
		i.onAppendHistogram = f
	}
}

// WithSTZeroSampleHook returns an InterceptorOption which hooks into calls to
// AppendSTZeroSample.
func WithSTZeroSampleHook(f func(ref storage.SeriesRef, l labels.Labels, t, st int64, next storage.Appender) (storage.SeriesRef, error)) InterceptorOption {
	return func(i *Interceptor) {
		i.onAppendSTZeroSample = f
	}
}

// WithHistogramSTZeroSampleHook returns an InterceptorOption which hooks into
// calls to AppendHistogramSTZeroSample.
func WithHistogramSTZeroSampleHook(f func(ref storage.SeriesRef, l labels.Labels, t, st int64, h *histogram.Histogram, fh *histogram.FloatHistogram, next storage.Appender) (storage.SeriesRef, error)) InterceptorOption {
	return func(i *Interceptor) {
		i.onAppendHistogramSTZeroSample = f
	}
}

// WithAppendV2Hook returns an InterceptorOption which hooks into calls to
// AppenderV2's Append. It is only used by AppenderV2; the V1 hooks are only
// used by Appender. next is nil if the Interceptor has no next appendable.
func WithAppendV2Hook(f func(ref storage.SeriesRef, l labels.Labels, st, t int64, v float64, h *histogram.Histogram, fh *histogram.FloatHistogram, opts storage.AppendV2Options, next storage.AppenderV2) (storage.SeriesRef, error)) InterceptorOption {
	return func(i *Interceptor) {
		i.onAppendV2 = f
	}
}

// WithAppendExemplarsV2Hook returns an InterceptorOption which hooks into calls
// to AppendExemplars of ExemplarAppenderV2, which appends exemplars without a
// sample. Exemplars appended together with a sample go through the hook of
// WithAppendV2Hook instead. It is only used by AppenderV2. Set it together with
// WithAppendV2Hook: an Interceptor with V1 hooks and no V2 hook sends V2
// appends to those V1 hooks through the adapter, and skips this hook. next is
// nil if the Interceptor has no next appendable.
func WithAppendExemplarsV2Hook(f func(ref storage.SeriesRef, l labels.Labels, exemplars []exemplar.Exemplar, next storage.AppenderV2) (storage.SeriesRef, error)) InterceptorOption {
	return func(i *Interceptor) {
		i.onAppendExemplarsV2 = f
	}
}

// WithComponentID returns an InterceptorOptions which is used to set the componentID of the Interceptor.
// This is useful for debugging
func WithComponentID(id string) InterceptorOption {
	return func(i *Interceptor) {
		i.componentID = id
	}
}

// Appender satisfies the Appendable interface.
func (i *Interceptor) Appender(ctx context.Context) storage.Appender {
	app := &interceptappender{
		interceptor: i,
	}
	if i.next != nil {
		// NOTE(appenderv2 migration): see the equivalent comment in Fanout.Appender.
		v1, ok := i.next.(storage.Appendable)
		if !ok {
			panic(fmt.Sprintf("interceptor next %T does not implement storage.Appendable", i.next))
		}
		app.child = v1.Appender(ctx)
	}
	return app
}

// AppenderV2 satisfies the AppendableV2 interface.
//
// If the Interceptor has V1 hooks but no V2 hook, AppenderV2 falls back to
// adapting the V1 appender, so that those hooks still run. This keeps
// Interceptors whose owners haven't added a V2 hook yet working on the V2
// path.
func (i *Interceptor) AppenderV2(ctx context.Context) storage.AppenderV2 {
	if i.onAppendV2 == nil && i.hasV1Hooks() {
		return adapter.AppenderV1AsV2(i.Appender(ctx))
	}

	app := &interceptappenderV2{
		interceptor: i,
	}
	if i.next != nil {
		app.child = i.next.AppenderV2(ctx)
	}
	return app
}

func (i *Interceptor) hasV1Hooks() bool {
	return i.onAppend != nil ||
		i.onAppendExemplar != nil ||
		i.onUpdateMetadata != nil ||
		i.onAppendHistogram != nil ||
		i.onAppendSTZeroSample != nil ||
		i.onAppendHistogramSTZeroSample != nil
}

func (i *Interceptor) String() string {
	return i.componentID + ".receiver"
}

type interceptappender struct {
	interceptor *Interceptor
	child       storage.Appender
}

func (a *interceptappender) SetOptions(opts *storage.AppendOptions) {
	if a.child != nil {
		a.child.SetOptions(opts)
	}
}

var _ storage.Appender = (*interceptappender)(nil)

// Append satisfies the Appender interface.
func (a *interceptappender) Append(ref storage.SeriesRef, l labels.Labels, t int64, v float64) (storage.SeriesRef, error) {
	if a.interceptor.onAppend != nil {
		return a.interceptor.onAppend(ref, l, t, v, a.child)
	}
	if a.child == nil {
		return 0, nil
	}
	return a.child.Append(ref, l, t, v)
}

// Commit satisfies the Appender interface.
func (a *interceptappender) Commit() error {
	if a.child == nil {
		return nil
	}
	return a.child.Commit()
}

// Rollback satisfies the Appender interface.
func (a *interceptappender) Rollback() error {
	if a.child == nil {
		return nil
	}
	return a.child.Rollback()
}

// AppendExemplar satisfies the Appender interface.
func (a *interceptappender) AppendExemplar(
	ref storage.SeriesRef,
	l labels.Labels,
	e exemplar.Exemplar,
) (storage.SeriesRef, error) {

	if a.interceptor.onAppendExemplar != nil {
		return a.interceptor.onAppendExemplar(ref, l, e, a.child)
	}
	if a.child == nil {
		return 0, nil
	}
	return a.child.AppendExemplar(ref, l, e)
}

// UpdateMetadata satisfies the Appender interface.
func (a *interceptappender) UpdateMetadata(
	ref storage.SeriesRef,
	l labels.Labels,
	m metadata.Metadata,
) (storage.SeriesRef, error) {

	if a.interceptor.onUpdateMetadata != nil {
		return a.interceptor.onUpdateMetadata(ref, l, m, a.child)
	}
	if a.child == nil {
		return 0, nil
	}
	return a.child.UpdateMetadata(ref, l, m)
}

func (a *interceptappender) AppendHistogram(
	ref storage.SeriesRef,
	l labels.Labels,
	t int64,
	h *histogram.Histogram,
	fh *histogram.FloatHistogram,
) (storage.SeriesRef, error) {

	if a.interceptor.onAppendHistogram != nil {
		return a.interceptor.onAppendHistogram(ref, l, t, h, fh, a.child)
	}
	if a.child == nil {
		return 0, nil
	}
	return a.child.AppendHistogram(ref, l, t, h, fh)
}

func (a *interceptappender) AppendSTZeroSample(
	ref storage.SeriesRef,
	l labels.Labels,
	t, st int64,
) (storage.SeriesRef, error) {

	if a.interceptor.onAppendSTZeroSample != nil {
		return a.interceptor.onAppendSTZeroSample(ref, l, t, st, a.child)
	}
	if a.child == nil {
		return 0, nil
	}
	return a.child.AppendSTZeroSample(ref, l, t, st)
}

func (a *interceptappender) AppendHistogramSTZeroSample(
	ref storage.SeriesRef,
	l labels.Labels,
	t, st int64,
	h *histogram.Histogram,
	fh *histogram.FloatHistogram,
) (storage.SeriesRef, error) {

	if a.interceptor.onAppendHistogramSTZeroSample != nil {
		return a.interceptor.onAppendHistogramSTZeroSample(ref, l, t, st, h, fh, a.child)
	}
	if a.child == nil {
		return 0, nil
	}
	return a.child.AppendHistogramSTZeroSample(ref, l, t, st, h, fh)
}

type interceptappenderV2 struct {
	interceptor *Interceptor
	child       storage.AppenderV2
}

var (
	_ storage.AppenderV2         = (*interceptappenderV2)(nil)
	_ storage.ExemplarAppenderV2 = (*interceptappenderV2)(nil)
)

// Append satisfies the AppenderV2 interface.
func (a *interceptappenderV2) Append(ref storage.SeriesRef, l labels.Labels, st, t int64, v float64, h *histogram.Histogram, fh *histogram.FloatHistogram, opts storage.AppendV2Options) (storage.SeriesRef, error) {
	if a.interceptor.onAppendV2 != nil {
		return a.interceptor.onAppendV2(ref, l, st, t, v, h, fh, opts, a.child)
	}
	if a.child == nil {
		return 0, nil
	}
	return a.child.Append(ref, l, st, t, v, h, fh, opts)
}

// AppendExemplars satisfies the storage.ExemplarAppenderV2 interface. It runs
// the hook of WithAppendExemplarsV2Hook, and without one the exemplars go
// straight to the child. Interceptors with V1 hooks and no V2 hook use the V1
// adapter instead, which runs the V1 exemplar hook.
func (a *interceptappenderV2) AppendExemplars(ref storage.SeriesRef, l labels.Labels, exemplars []exemplar.Exemplar) (storage.SeriesRef, error) {
	if a.interceptor.onAppendExemplarsV2 != nil {
		return a.interceptor.onAppendExemplarsV2(ref, l, exemplars, a.child)
	}
	if a.child == nil {
		return 0, nil
	}
	return adapter.AppendExemplars(a.child, ref, l, exemplars)
}

// Commit satisfies the AppenderV2 interface.
func (a *interceptappenderV2) Commit() error {
	if a.child == nil {
		return nil
	}
	return a.child.Commit()
}

// Rollback satisfies the AppenderV2 interface.
func (a *interceptappenderV2) Rollback() error {
	if a.child == nil {
		return nil
	}
	return a.child.Rollback()
}
