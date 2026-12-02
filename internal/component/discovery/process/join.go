//go:build linux

package process

import "github.com/grafana/alloy/internal/component/discovery"

type joinTargets struct {
	byID      map[string]discovery.Target
	withoutID []discovery.Target
}

func indexJoinTargets(targets []discovery.Target) joinTargets {
	index := joinTargets{byID: make(map[string]discovery.Target, len(targets))}
	for _, target := range targets {
		if id := getContainerIDFromTarget(target); id != "" {
			index.byID[id] = target
		} else {
			index.withoutID = append(index.withoutID, target)
		}
	}
	return index
}

func (index joinTargets) hasNewIDs(previous joinTargets) bool {
	for id := range index.byID {
		if _, ok := previous.byID[id]; !ok {
			return true
		}
	}
	return false
}

func (index joinTargets) join(processes []discovery.Target, joinOnly bool) []discovery.Target {
	var res []discovery.Target
	if !joinOnly {
		res = make([]discovery.Target, 0, len(processes)+len(index.byID)+len(index.withoutID))
		res = append(res, index.withoutID...)
	}
	for _, p := range processes {
		container, ok := index.byID[getContainerIDFromTarget(p)]
		if !ok {
			if !joinOnly {
				res = append(res, p)
			}
			continue
		}
		merged := discovery.NewTargetBuilderFrom(p)
		merged.MergeWith(container)
		res = append(res, merged.Target())
	}
	if !joinOnly {
		for _, target := range index.byID {
			res = append(res, target)
		}
	}
	return res
}
