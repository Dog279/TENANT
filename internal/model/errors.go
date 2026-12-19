package model

import "errors"

var (
	ErrEndpointDown = errors.New("model: endpoint down")

	ErrContextOverflow = errors.New("model: context window exceeded")

	ErrRateLimited = errors.New("model: rate limited")

	ErrInsufficientBalance = errors.New("model: insufficient balance / quota exhausted (recharge or check plan)")

	ErrCancelled = errors.New("model: cancelled")

	ErrInvalidRequest = errors.New("model: invalid request")

	ErrInternal = errors.New("model: internal error")

	ErrRoleNotRegistered = errors.New("model: role not registered")

	ErrDuplicateProfile = errors.New("model: duplicate profile ID")

	ErrInvalidProfile = errors.New("model: invalid profile")
)
