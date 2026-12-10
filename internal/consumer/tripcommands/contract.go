//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package tripcommands

import (
	"context"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/infra/kafka"
	"github.com/oant25/go_course/internal/model"
)

type commandCreator interface {
	ExecuteCommand(context.Context, uuid.UUID, model.CreateTripInput) (bool, error)
}

type publisher interface {
	Publish(context.Context, kafka.Message) error
}
