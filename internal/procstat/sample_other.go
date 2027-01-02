//go:build !darwin

package procstat

func (s *Sampler) sample() (Snapshot, error) { return s.sampleProcfs() }
