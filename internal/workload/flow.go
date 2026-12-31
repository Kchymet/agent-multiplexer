package workload

type waitKey struct {
	group, id int64
}

func observeWait(waits map[waitKey]interval, e Evidence) {
	key := waitKey{e.Group, e.Wait}
	x := waits[key]
	if e.Kind == Blocked {
		if x.start == 0 || e.At < x.start {
			x.start = e.At
		}
	} else if x.end == 0 || e.At < x.end {
		x.end = e.At
	}
	waits[key] = x
}

type Flow struct {
	ProjectChange
	BlockedMS                *int64
	ByGroupMS                map[int64]int64
	Open, Unmatched          int
	ElapsedMS                int64
	BlockedShare, Efficiency *float64
	ActiveMS                 *int64
}

type flowState struct {
	byGroup         map[int64][]interval
	elapsed         int64
	active          []interval
	open, unmatched int
}

func (f *flowState) add(waits map[waitKey]interval, active []interval, start, end int64) {
	if f.byGroup == nil {
		f.byGroup = map[int64][]interval{}
	}
	f.elapsed = max(f.elapsed, end-start)
	for _, x := range active {
		x.start = max(start, x.start)
		x.end = min(end, x.end)
		if x.start < x.end {
			f.active = append(f.active, x)
		}
	}
	for key, x := range waits {
		if x.start == 0 || x.end != 0 && x.end < x.start {
			f.unmatched++
			continue
		}
		if x.start > end {
			continue
		}
		if x.end == 0 {
			f.open++
			x.end = end
		}
		x.start = max(x.start, start)
		x.end = min(x.end, end)
		if x.end >= x.start {
			f.byGroup[key.group] = append(f.byGroup[key.group], x)
		}
	}
}

func (f *flowState) report(k ProjectChange) Flow {
	r := Flow{ProjectChange: k, ByGroupMS: map[int64]int64{}, ElapsedMS: f.elapsed, Open: f.open, Unmatched: f.unmatched}
	var all []interval
	for group, xs := range f.byGroup {
		r.ByGroupMS[group] = duration(xs)
		all = append(all, xs...)
	}
	if len(all) > 0 {
		n := duration(all)
		r.BlockedMS = &n
		if f.elapsed > 0 {
			v := float64(n) / float64(f.elapsed)
			r.BlockedShare = &v
		}
	}
	if len(f.active) > 0 && f.elapsed > 0 {
		// |active \ blocked| = |active union blocked| - |blocked|.
		blocked := duration(all)
		active := duration(append(all, f.active...)) - blocked
		r.ActiveMS = &active
		v := float64(active) / float64(f.elapsed)
		r.Efficiency = &v
	}
	return r
}
