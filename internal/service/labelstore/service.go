package labelstore

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
	"weak"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/value"
	"github.com/prometheus/prometheus/scrape"

	"github.com/grafana/alloy/internal/featuregate"
	alloy_service "github.com/grafana/alloy/internal/service"
)

const ServiceName = "labelstore"

type Service struct {
	// Clustered scrape refs live here instead of labelsHashToGlobal. Only
	// series with multiple targets need an additional owner list.
	scraped             [256]map[uint64]scrapeRef
	shared              map[uint64][]weak.Pointer[scrape.Target]
	log                 *slog.Logger
	mut                 sync.Mutex
	globalRefID         uint64
	mappings            map[string]*remoteWriteMapping
	labelsHashToGlobal  map[uint64]uint64
	staleGlobals        map[uint64]*staleMarker
	totalIDs            *prometheus.Desc
	idsInRemoteWrapping *prometheus.Desc
	lastStaleCheck      prometheus.Gauge
}
type staleMarker struct {
	orphan          bool
	globalID        uint64
	lastMarkedStale time.Time
	labelHash       uint64
}

type Arguments struct{}

var (
	_ alloy_service.Service = (*Service)(nil)
	_ alloy_service.Service = (*disabledStore)(nil)
)

type LabelStoreService interface {
	alloy_service.Service
	LabelStore
}

func New(l *slog.Logger, r prometheus.Registerer, enabled ...bool) LabelStoreService {
	if l == nil {
		l = slog.New(slog.DiscardHandler)
	}

	e := true
	if len(enabled) != 0 {
		e = enabled[0]
	}

	if !e {
		l.Info("labelstore service is disabled")
		return disabledStore{}
	}

	return newLabelStore(l, r)
}

func newLabelStore(l *slog.Logger, r prometheus.Registerer) *Service {
	s := &Service{
		log:                 l,
		globalRefID:         0,
		mappings:            make(map[string]*remoteWriteMapping),
		labelsHashToGlobal:  make(map[uint64]uint64),
		staleGlobals:        make(map[uint64]*staleMarker),
		totalIDs:            prometheus.NewDesc("alloy_labelstore_global_ids_count", "Total number of global ids.", nil, nil),
		idsInRemoteWrapping: prometheus.NewDesc("alloy_labelstore_remote_store_ids_count", "Total number of ids per remote write", []string{"remote_name"}, nil),
		lastStaleCheck: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "alloy_labelstore_last_stale_check_timestamp",
			Help: "Last time stale check was ran expressed in unix timestamp.",
		}),
	}

	_ = r.Register(s.lastStaleCheck)
	_ = r.Register(s)
	return s
}

// Definition returns the Definition of the Service.
// Definition must always return the same value across all
// calls.
func (s *Service) Definition() alloy_service.Definition {
	return alloy_service.Definition{
		Name:       ServiceName,
		ConfigType: Arguments{},
		DependsOn:  nil,
		Stability:  featuregate.StabilityGenerallyAvailable,
	}
}

func (s *Service) Describe(m chan<- *prometheus.Desc) {
	m <- s.totalIDs
	m <- s.idsInRemoteWrapping
}

func (s *Service) Collect(m chan<- prometheus.Metric) {
	s.mut.Lock()
	defer s.mut.Unlock()

	count := len(s.labelsHashToGlobal)
	for _, bucket := range s.scraped {
		count += len(bucket)
	}
	m <- prometheus.MustNewConstMetric(s.totalIDs, prometheus.GaugeValue, float64(count))
	for name, rw := range s.mappings {
		m <- prometheus.MustNewConstMetric(s.idsInRemoteWrapping, prometheus.GaugeValue, float64(len(rw.globalToLocal)), name)
	}
}

// Run starts a Service. Run must block until the provided
// context is canceled. Returning an error should be treated
// as a fatal error for the Service.
func (s *Service) Run(ctx context.Context, host alloy_service.Host) error {
	staleCheck := time.NewTicker(10 * time.Minute)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-staleCheck.C:
			s.CheckAndRemoveStaleMarkers()
		}
	}
}

// Update updates a Service at runtime. Update is never
// called if [Definition.ConfigType] is nil. newConfig will
// be the same type as ConfigType; if ConfigType is a
// pointer to a type, newConfig will be a pointer to the
// same type.
//
// Update will be called once before Run, and may be called
// while Run is active.
func (s *Service) Update(_ any) error {
	return nil
}

// Data returns the Data associated with a Service. Data
// must always return the same value across multiple calls,
// as callers are expected to be able to cache the result.
//
// Data may be invoked before Run.
func (s *Service) Data() any {
	return s
}

// AddLocalLink is called by a remote_write endpoint component to add mapping from local ref and global ref
func (s *Service) AddLocalLink(componentID string, globalRefID uint64, localRefID uint64) {
	s.mut.Lock()
	defer s.mut.Unlock()

	s.addLocalLink(componentID, globalRefID, localRefID)
}

func (s *Service) addLocalLink(componentID string, globalRefID uint64, localRefID uint64) {
	// If the mapping doesn't exist then we need to create it
	m, found := s.mappings[componentID]
	if !found {
		m = &remoteWriteMapping{
			RemoteWriteID: componentID,
			localToGlobal: make(map[uint64]uint64),
			globalToLocal: make(map[uint64]uint64),
		}
		s.mappings[componentID] = m
	}

	m.localToGlobal[localRefID] = globalRefID
	m.globalToLocal[globalRefID] = localRefID
}

// ReplaceLocalLink updates an existing local to global mapping for a component.
func (s *Service) ReplaceLocalLink(componentID string, globalRefID uint64, cachedLocalRef uint64, newLocalRef uint64) {
	s.mut.Lock()
	defer s.mut.Unlock()

	m, found := s.mappings[componentID]
	// If we don't have a mapping yet there's nothing to replace
	if !found {
		s.addLocalLink(componentID, globalRefID, newLocalRef)
		return
	}

	// Delete the old mapping
	delete(m.localToGlobal, cachedLocalRef)
	// Add the new mapping
	m.localToGlobal[newLocalRef] = globalRefID
	m.globalToLocal[globalRefID] = newLocalRef
}

// GetOrAddGlobalRefID is used to create a global refid for a labelset
func (s *Service) GetOrAddGlobalRefID(l labels.Labels) uint64 {
	return s.GetOrAddScrapeRef(l, nil)
}

// The scrape loop retains its target for the lifetime of its cached refs.
// A weak pointer lets us observe retirement without extending that lifetime.
type scrapeRef struct {
	id     uint64
	target weak.Pointer[scrape.Target]
}

// GetOrAddScrapeRef tracks a ref only if every writer has a known target.
func (s *Service) GetOrAddScrapeRef(l labels.Labels, target *scrape.Target) uint64 {
	if l.IsEmpty() {
		return 0
	}
	hash := l.Hash()
	s.mut.Lock()
	defer s.mut.Unlock()

	if id, ok := s.labelsHashToGlobal[hash]; ok {
		// A writer without a target may still be using this ref.
		return id
	}
	bucket := s.scraped[uint8(hash)]
	ref, found := bucket[hash]
	if !found {
		s.globalRefID++
		ref.id = s.globalRefID
	} else if marker := s.staleGlobals[ref.id]; marker != nil && marker.orphan {
		delete(s.staleGlobals, ref.id)
	}

	if target == nil {
		if found {
			delete(bucket, hash)
			delete(s.shared, hash)
		}
		s.labelsHashToGlobal[hash] = ref.id
		return ref.id
	}

	owner := weak.Make(target)
	if found && ref.target.Value() != nil {
		if ref.target != owner && !slices.Contains(s.shared[hash], owner) {
			if s.shared == nil {
				s.shared = make(map[uint64][]weak.Pointer[scrape.Target])
			}
			s.shared[hash] = append(s.shared[hash], owner)
		}
		return ref.id
	}

	if bucket == nil {
		bucket = make(map[uint64]scrapeRef)
		s.scraped[uint8(hash)] = bucket
	}
	ref.target = owner
	bucket[hash] = ref
	return ref.id
}

// markOrphans starts the local grace period without sending stale samples
// downstream. Release the lock between buckets to let active scrapes proceed.
func (s *Service) markOrphans() {
	for i := range s.scraped {
		s.mut.Lock()
		for hash, ref := range s.scraped[i] {
			if others := s.shared[hash]; len(others) > 0 {
				others = slices.DeleteFunc(others, func(t weak.Pointer[scrape.Target]) bool { return t.Value() == nil })
				if len(others) > 0 && ref.target.Value() == nil {
					ref.target = others[len(others)-1]
					s.scraped[i][hash] = ref
					others = others[:len(others)-1]
				}
				if len(others) == 0 {
					delete(s.shared, hash)
				} else {
					s.shared[hash] = others
				}
			}
			if ref.target.Value() == nil && s.staleGlobals[ref.id] == nil {
				s.staleGlobals[ref.id] = &staleMarker{globalID: ref.id, labelHash: hash, lastMarkedStale: time.Now(), orphan: true}
			}
		}
		s.mut.Unlock()
	}
}

// GetGlobalRefID returns the global refid for a labelset, or 0 if there is
// none. Unlike GetOrAddGlobalRefID, it does not create an id.
func (s *Service) GetGlobalRefID(l labels.Labels) uint64 {
	if l.IsEmpty() {
		return 0
	}

	s.mut.Lock()
	defer s.mut.Unlock()

	hash := l.Hash()
	if id, ok := s.labelsHashToGlobal[hash]; ok {
		return id
	}
	return s.scraped[uint8(hash)][hash].id
}

// GetLocalRefID returns the local refid for a component global combo, or 0 if not found
func (s *Service) GetLocalRefID(componentID string, globalRefID uint64) uint64 {
	s.mut.Lock()
	defer s.mut.Unlock()

	m, found := s.mappings[componentID]
	if !found {
		return 0
	}
	local := m.globalToLocal[globalRefID]
	return local
}

func (s *Service) TrackStaleness(ids []StalenessTracker) {
	var (
		toAdd    = make([]*staleMarker, 0)
		toRemove = make([]uint64, 0)
		now      = time.Now()
	)

	for _, id := range ids {
		if value.IsStaleNaN(id.Value) {
			toAdd = append(toAdd, &staleMarker{
				globalID:        id.GlobalRefID,
				lastMarkedStale: now,
				labelHash:       id.Labels.Hash(),
			})
		} else {
			toRemove = append(toRemove, id.GlobalRefID)
		}
	}

	s.mut.Lock()
	defer s.mut.Unlock()

	for _, marker := range toAdd {
		s.staleGlobals[marker.globalID] = marker
	}
	for _, id := range toRemove {
		// A live write without a fresh acquisition contradicts our ownership history.
		if m := s.staleGlobals[id]; m != nil && m.orphan {
			delete(s.scraped[uint8(m.labelHash)], m.labelHash)
			delete(s.shared, m.labelHash)
			s.labelsHashToGlobal[m.labelHash] = id
		}
		delete(s.staleGlobals, id)
	}
}

// staleDuration determines how long we should wait after a stale value is received to GC that value
var staleDuration = time.Minute * 10

// CheckAndRemoveStaleMarkers is called to garbage collect and items that have grown stale over stale duration (10m)
func (s *Service) CheckAndRemoveStaleMarkers() {
	s.markOrphans()
	s.mut.Lock()
	defer s.mut.Unlock()

	s.lastStaleCheck.Set(float64(time.Now().Unix()))
	s.log.Debug("labelstore removing stale markers")
	curr := time.Now()
	idsToBeGCed := make([]*staleMarker, 0)
	for _, stale := range s.staleGlobals {
		// If the difference between now and the last time the stale was marked doesn't exceed stale then let it stay
		if curr.Sub(stale.lastMarkedStale) < staleDuration {
			continue
		}
		idsToBeGCed = append(idsToBeGCed, stale)
	}

	s.log.Debug("number of ids to remove", "count", len(idsToBeGCed))

	for _, marker := range idsToBeGCed {
		delete(s.staleGlobals, marker.globalID)
		delete(s.scraped[uint8(marker.labelHash)], marker.labelHash)
		delete(s.shared, marker.labelHash)
		delete(s.labelsHashToGlobal, marker.labelHash)
		// Delete our mapping keys
		for _, mapping := range s.mappings {
			mapping.deleteStaleIDs(marker.globalID)
		}
	}
}

func (s *Service) Clear() {
	s.mut.Lock()
	defer s.mut.Unlock()

	clear(s.scraped[:])
	clear(s.shared)
	s.globalRefID = 0
	s.mappings = make(map[string]*remoteWriteMapping)
	s.labelsHashToGlobal = make(map[uint64]uint64)
	s.staleGlobals = make(map[uint64]*staleMarker)
}

func (s *Service) Enabled() bool {
	return true
}

func (rw *remoteWriteMapping) deleteStaleIDs(globalID uint64) {
	localID, found := rw.globalToLocal[globalID]
	if !found {
		return
	}
	delete(rw.globalToLocal, globalID)
	delete(rw.localToGlobal, localID)
}

// remoteWriteMapping maps a remote_write to a set of global ids
type remoteWriteMapping struct {
	RemoteWriteID string
	localToGlobal map[uint64]uint64
	globalToLocal map[uint64]uint64
}

type disabledStore struct{}

func (d disabledStore) Definition() alloy_service.Definition {
	return alloy_service.Definition{
		Name:       ServiceName,
		ConfigType: Arguments{},
		DependsOn:  nil,
		Stability:  featuregate.StabilityGenerallyAvailable,
	}
}

func (d disabledStore) Run(ctx context.Context, host alloy_service.Host) error {
	<-ctx.Done()
	return nil
}

func (d disabledStore) Update(newConfig any) error {
	return nil
}

func (d disabledStore) Data() any {
	return d
}

func (d disabledStore) AddLocalLink(componentID string, globalRefID uint64, localRefID uint64) {
}

func (d disabledStore) GetOrAddGlobalRefID(l labels.Labels) uint64 {
	return 0
}

func (d disabledStore) GetGlobalRefID(l labels.Labels) uint64 {
	return 0
}

func (d disabledStore) GetLocalRefID(componentID string, globalRefID uint64) uint64 {
	return 0
}

func (d disabledStore) TrackStaleness(ids []StalenessTracker) {
}

func (d disabledStore) CheckAndRemoveStaleMarkers() {
}

func (d disabledStore) ReplaceLocalLink(componentID string, globalRefID uint64, cachedLocalRef uint64, newLocalRef uint64) {
}

func (d disabledStore) Clear() {
}

func (d disabledStore) Enabled() bool {
	return false
}
