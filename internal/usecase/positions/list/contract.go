//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}_test

package list

import (
	"context"

	"github.com/google/uuid"

	"github.com/oant25/go_course/internal/model"
)

type repository interface {
	ListPositions(context.Context, uuid.UUID) ([]model.Position, error)
}
