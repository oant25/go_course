package grpcerror

import (
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/oant25/go_course/internal/domain/trip"
)

func Status(err error) error {
	if err == nil {
		return nil
	}
	var validation *trip.ValidationError
	switch {
	case errors.Is(err, trip.ErrInvalidState):
		return status.Error(codes.Internal, "Внутренняя ошибка сервиса")
	case errors.Is(err, trip.ErrTripNotFound):
		return status.Error(codes.NotFound, "Поездка не найдена")
	case errors.Is(err, trip.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, "Поездка уже завершена")
	case errors.Is(err, trip.ErrDriverBusy):
		return status.Error(codes.AlreadyExists, "У водителя уже есть активная поездка")
	case errors.As(err, &validation):
		return status.Error(codes.InvalidArgument, validation.Error())
	}
	if grpcStatus, ok := status.FromError(err); ok && grpcStatus.Code() != codes.Internal && grpcStatus.Code() != codes.Unknown {
		return status.Error(grpcStatus.Code(), grpcStatus.Code().String())
	}
	return status.Error(codes.Internal, "Внутренняя ошибка сервиса")
}
