package config

import "time"

const (
	positionCheckIntervalEnv = "POSITION_CHECK_INTERVAL"
	positionStaleAfterEnv    = "POSITION_STALE_AFTER"
	positionWorkersEnv       = "POSITION_WORKERS"
	positionQueueSizeEnv     = "POSITION_QUEUE_SIZE"
	pushGRPCAddrEnv          = "PUSH_GRPC_ADDR"
	pushRequestTimeoutEnv    = "PUSH_REQUEST_TIMEOUT"
)

type Positions struct {
	CheckInterval, StaleAfter, RequestTimeout time.Duration
	Workers, QueueSize                        int
	PushAddr                                  string
}

func (r *reader) positions() Positions {
	return Positions{
		CheckInterval:  r.duration(positionCheckIntervalEnv),
		StaleAfter:     r.duration(positionStaleAfterEnv),
		RequestTimeout: r.duration(pushRequestTimeoutEnv),
		Workers:        int(r.int32(positionWorkersEnv, 1)),
		QueueSize:      int(r.int32(positionQueueSizeEnv, 1)),
		PushAddr:       r.address(pushGRPCAddrEnv, true),
	}
}
