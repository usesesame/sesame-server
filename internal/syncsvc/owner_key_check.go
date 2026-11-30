package syncsvc

import (
	"context"
	"crypto/subtle"
	"errors"
)

var (
	ErrOwnerKeyMismatch         = errors.New("the sync owner key secret is not the one the stored vaults were saved with")
	ErrOwnerKeyCheckUnsupported = errors.New("this sync storage cannot check the owner key secret")
)

type OwnerKeyCheckStorage interface {
	BindOwnerKeyCheck(ctx context.Context, check string) (bound string, err error)
	AnyVault(ctx context.Context) (bool, error)
}

func (s *Service) BindOwnerKeyCheck(ctx context.Context, check string) error {
	storage, ok := s.ownerKeyCheckStorage()
	if !ok {
		return ErrOwnerKeyCheckUnsupported
	}
	if check == "" {
		return ErrInvalid
	}
	bound, err := storage.BindOwnerKeyCheck(ctx, check)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(bound), []byte(check)) != 1 {
		return ErrOwnerKeyMismatch
	}
	return nil
}

func (s *Service) HasVaults(ctx context.Context) (bool, error) {
	storage, ok := s.ownerKeyCheckStorage()
	if !ok {
		return false, ErrOwnerKeyCheckUnsupported
	}
	return storage.AnyVault(ctx)
}

func (s *Service) ownerKeyCheckStorage() (OwnerKeyCheckStorage, bool) {
	storage := s.storage
	if keeper, ok := storage.(nonceKeeper); ok {
		storage = keeper.inner
	}
	checked, ok := storage.(OwnerKeyCheckStorage)
	return checked, ok
}
