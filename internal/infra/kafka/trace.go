package kafka

import (
	"slices"
	"strings"

	"github.com/twmb/franz-go/pkg/kgo"
)

type recordCarrier struct{ record *kgo.Record }

func (c recordCarrier) Get(key string) string {
	for _, header := range slices.Backward(c.record.Headers) {
		if strings.EqualFold(header.Key, key) {
			return string(header.Value)
		}
	}
	return ""
}

func (c recordCarrier) Set(key, value string) {
	c.record.Headers = append(c.record.Headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
}

func (c recordCarrier) Keys() []string {
	keys := make([]string, 0, len(c.record.Headers))
	for _, header := range c.record.Headers {
		keys = append(keys, header.Key)
	}
	return keys
}
