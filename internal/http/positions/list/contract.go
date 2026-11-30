//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package list

import (
	"context"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/model"
)

type usecase interface {
	Execute(context.Context, uuid.UUID) ([]model.Position, error)
}
