package config

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	grpcAddrEnv = "GRPC_ADDR"
	brokersEnv  = "BROKER_BROKERS"
	dlqTopicEnv = "TRIP_COMMANDS_DLQ_TOPIC"
)

type Broker struct {
	Brokers       []string
	EventsTopic   string
	CommandsTopic string
	DLQTopic      string
	Group         string
	Workers       int
	Timeout       time.Duration
}

func (r *reader) broker() Broker {
	cfg := Broker{
		EventsTopic:   r.string("TRIP_EVENTS_TOPIC"),
		CommandsTopic: r.string("TRIP_COMMANDS_TOPIC"),
		DLQTopic:      r.string(dlqTopicEnv),
		Group:         r.string("CONSUMER_GROUP"),
		Workers:       int(r.int32("CONSUMER_WORKERS", 1)),
		Timeout:       r.duration("BROKER_REQUEST_TIMEOUT"),
	}
	if cfg.DLQTopic != "" && cfg.DLQTopic == cfg.CommandsTopic {
		r.fail(dlqTopicEnv, errors.New("топик DLQ должен отличаться от топика команд"))
	}
	if raw := r.string(brokersEnv); raw != "" {
		for part := range strings.SplitSeq(raw, ",") {
			addr := strings.TrimSpace(part)
			if !validAddress(addr, true) {
				r.fail(brokersEnv, errors.New("ожидается список адресов host:port через запятую"))
				break
			}
			cfg.Brokers = append(cfg.Brokers, addr)
		}
	}
	return cfg
}

func (r *reader) address(name string, needHost bool) string {
	raw := r.string(name)
	if raw != "" && !validAddress(raw, needHost) {
		r.fail(name, errors.New("ожидается сетевой адрес host:port"))
		return ""
	}
	return raw
}

func validAddress(addr string, needHost bool) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || (needHost && host == "") || strings.ContainsAny(host, "/@?# \t") {
		return false
	}
	number, err := strconv.ParseUint(port, 10, 16)
	return err == nil && number > 0
}
