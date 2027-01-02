// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dagucloud/dagu/v3/internal/agentkey"
	"github.com/dagucloud/dagu/v3/internal/cmn/crypto"
	"github.com/dagucloud/dagu/v3/internal/persis"
)

var _ agentkey.Store = (*AgentKeyStore)(nil)

var errAgentKeyNoEncryptor = errors.New("agent key store: the encryption key of the server is not available")

// AgentKeyStore implements [agentkey.Store] over a [persis.Collection], one
// record per agent keyed by its name.
type AgentKeyStore struct {
	records recordHelper
	enc     *crypto.Encryptor
}

// agentKeyRecord is the stored form of an [agentkey.Key].
type agentKeyRecord struct {
	Agent     string    `json:"agent"`
	CLI       string    `json:"cli"`
	KeyEnc    string    `json:"key_enc"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NewAgentKeyStore creates an AgentKeyStore backed by col, whose values enc
// encrypts. With a nil enc, no key can be set or read.
func NewAgentKeyStore(col persis.Collection, enc *crypto.Encryptor) *AgentKeyStore {
	return &AgentKeyStore{records: recordHelper{col: col, name: "agent key store"}, enc: enc}
}

// List implements [agentkey.Store].
func (s *AgentKeyStore) List(ctx context.Context) ([]agentkey.Key, error) {
	recs, err := s.records.listTolerant(ctx, "", "agent key")
	if err != nil {
		return nil, err
	}
	keys := make([]agentkey.Key, 0, len(recs))
	for _, rec := range recs {
		stored, err := decodeAgentKey(rec)
		if err != nil {
			if err := s.records.tolerate(ctx, "agent key", rec.ID, err); err != nil {
				return nil, err
			}
			continue
		}
		keys = append(keys, agentkey.Key{Agent: stored.Agent, CLI: stored.CLI, UpdatedAt: stored.UpdatedAt})
	}
	return keys, nil
}

// Get implements [agentkey.Store].
func (s *AgentKeyStore) Get(ctx context.Context, agent string) (*agentkey.Key, error) {
	rec, err := s.records.get(ctx, agent, agentkey.ErrNotFound)
	if err != nil {
		return nil, err
	}
	stored, err := decodeAgentKey(rec)
	if err != nil {
		return nil, err
	}
	if s.enc == nil {
		return nil, errAgentKeyNoEncryptor
	}
	value, err := s.enc.Decrypt(stored.KeyEnc)
	if err != nil {
		return nil, fmt.Errorf("agent key store: decrypt the key of %q: %w", agent, err)
	}
	return &agentkey.Key{Agent: stored.Agent, CLI: stored.CLI, Value: value, UpdatedAt: stored.UpdatedAt}, nil
}

// Set implements [agentkey.Store].
func (s *AgentKeyStore) Set(ctx context.Context, key agentkey.Key) error {
	if s.enc == nil {
		return errAgentKeyNoEncryptor
	}
	enc, err := s.enc.Encrypt(key.Value)
	if err != nil {
		return fmt.Errorf("agent key store: encrypt the key of %q: %w", key.Agent, err)
	}
	return s.records.put(ctx, key.Agent, agentKeyRecord{Agent: key.Agent, CLI: key.CLI, KeyEnc: enc, UpdatedAt: key.UpdatedAt})
}

// Delete implements [agentkey.Store].
func (s *AgentKeyStore) Delete(ctx context.Context, agent string) error {
	return s.records.delete(ctx, agent, agentkey.ErrNotFound, "agent key")
}

func decodeAgentKey(rec *persis.Record) (*agentKeyRecord, error) {
	var stored agentKeyRecord
	if err := persis.Decode(rec, &stored); err != nil {
		return nil, fmt.Errorf("agent key store: decode the key of %q: %w", rec.ID, err)
	}
	return &stored, nil
}
