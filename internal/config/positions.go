package config

import (
	"errors"
	"net/url"
	"time"
)

const (
	positionCheckIntervalEnv = "POSITION_CHECK_INTERVAL"
	positionStaleAfterEnv    = "POSITION_STALE_AFTER"
	positionWorkersEnv       = "POSITION_WORKERS"
	positionQueueSizeEnv     = "POSITION_QUEUE_SIZE"
	pushHTTPURLEnv           = "PUSH_HTTP_URL"
	pushRequestTimeoutEnv    = "PUSH_REQUEST_TIMEOUT"
)

type Positions struct {
	CheckInterval, StaleAfter, RequestTimeout time.Duration
	Workers, QueueSize                        int
	PushURL                                   string
}

func (r *reader) positions() Positions {
	return Positions{
		CheckInterval:  r.duration(positionCheckIntervalEnv),
		StaleAfter:     r.duration(positionStaleAfterEnv),
		RequestTimeout: r.duration(pushRequestTimeoutEnv),
		Workers:        int(r.int32(positionWorkersEnv, 1)),
		QueueSize:      int(r.int32(positionQueueSizeEnv, 1)),
		PushURL:        r.pushURL(),
	}
}

func (r *reader) pushURL() string {
	raw := r.string(pushHTTPURLEnv)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		r.fail(pushHTTPURLEnv, errors.New("ожидается базовый URL HTTP или HTTPS без пути и учётных данных"))
		return ""
	}
	return raw
}
