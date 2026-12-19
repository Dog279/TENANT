package sandbox

const (
	jobLimitProcessTime   uint32 = 0x00000002
	jobLimitActiveProcess uint32 = 0x00000008
	jobLimitJobMemory     uint32 = 0x00000200
	jobLimitKillOnClose   uint32 = 0x00002000
)

type jobLimits struct {
	Flags                   uint32
	ActiveProcessLimit      uint32
	JobMemoryLimit          uint64
	PerProcessUserTime100ns int64
}

func jobLimitsFrom(l Limits) jobLimits {
	jl := jobLimits{Flags: jobLimitKillOnClose}
	if l.MaxPIDs > 0 {
		jl.Flags |= jobLimitActiveProcess
		jl.ActiveProcessLimit = uint32(l.MaxPIDs)
	}
	if l.MemoryBytes > 0 {
		jl.Flags |= jobLimitJobMemory
		jl.JobMemoryLimit = uint64(l.MemoryBytes)
	}
	if l.CPU > 0 {
		jl.Flags |= jobLimitProcessTime
		jl.PerProcessUserTime100ns = l.CPU.Nanoseconds() / 100
	}
	return jl
}
