package transport

import (
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domain "github.com/Kirill0230/template-go-avito/internal/domain/trip"
)

func StatusError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrInvalidPrice),
		errors.Is(err, domain.ErrInvalidCoordinates),
		errors.Is(err, domain.ErrInvalidRecordedAt):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, domain.ErrTripNotFound):
		return status.Error(codes.NotFound, domain.ErrTripNotFound.Error())
	case errors.Is(err, domain.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, domain.ErrTripCompleted.Error())
	case errors.Is(err, domain.ErrDriverBusy):
		return status.Error(codes.AlreadyExists, domain.ErrDriverBusy.Error())
	default:
		return internalError{err}
	}
}

type internalError struct{ cause error }

func (e internalError) Error() string { return e.cause.Error() }
func (e internalError) Unwrap() error { return e.cause }
func (e internalError) GRPCStatus() *status.Status {
	return status.New(codes.Internal, "internal server error")
}
