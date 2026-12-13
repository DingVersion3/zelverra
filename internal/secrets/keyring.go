package secrets

import (
	"context"
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

// service is the name Zelverra's entries are filed under in the OS store.
const service = "zelverra"

type keyringStore struct{}

func (keyringStore) Get(_ context.Context, name string) (string, error) {
	v, err := keyring.Get(service, name)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read secret from credential store: %w", err)
	}
	return v, nil
}

func (keyringStore) Set(_ context.Context, name, value string) error {
	if err := keyring.Set(service, name, value); err != nil {
		return fmt.Errorf("save secret to credential store: %w", err)
	}
	return nil
}

func (keyringStore) Delete(_ context.Context, name string) error {
	err := keyring.Delete(service, name)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("delete secret from credential store: %w", err)
	}
	return nil
}

func (keyringStore) DeleteAll(_ context.Context) error {
	err := keyring.DeleteAll(service)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("delete secrets from credential store: %w", err)
	}
	return nil
}

func (keyringStore) Backend() Backend { return BackendKeyring }

// keyringWorks checks the OS store by writing, reading and deleting a probe.
func keyringWorks() bool {
	const probe = "zelverra.probe"
	if err := keyring.Set(service, probe, "ok"); err != nil {
		return false
	}
	v, err := keyring.Get(service, probe)
	_ = keyring.Delete(service, probe)
	return err == nil && v == "ok"
}
