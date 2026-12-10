//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package tripevents

import (
	"context"

	"github.com/oant25/go_course/internal/infra/kafka"
)

type publisher interface {
	Publish(context.Context, kafka.Message) error
}
