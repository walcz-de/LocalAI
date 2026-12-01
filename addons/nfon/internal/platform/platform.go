// SPDX-License-Identifier: MIT

// Package platform is the connector route of the NFON add-on. It carries no
// messages: a binding of kind nfon holds the API key (KeyID:Secret) and the
// K-Accounts the tools may use. The host's Test call asks "me", which carries
// the key but not the account, so it makes no request. Here "me" only refuses a
// key that is not written as KeyID:Secret; it never sends the key anywhere, so
// a mistyped key cannot count as a failed login at NFON.
package platform

import (
	"context"
	"errors"
	"time"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/addons/nfon/internal/napi"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Kind is the one kind of binding this add-on serves.
const Kind = "nfon"

// ErrNoMessages is what the ops that send answer.
var ErrNoMessages = errors.New("this add-on does not carry messages")

// Platform is NFON as a connector.Platform.
type Platform struct{}

var _ connector.Platform = Platform{}

func (Platform) Kind() string  { return Kind }
func (Platform) MaxRunes() int { return 4000 }

// Poll returns no update. It waits for the time the host allows so the loop
// of an enabled binding does not spin.
func (Platform) Poll(ctx context.Context, _ string, _ int64, wait int) ([]contract.ConnectorMessage, error) {
	if wait <= 0 {
		return nil, nil
	}
	t := time.NewTimer(time.Duration(wait) * time.Second)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.C:
		return nil, nil
	}
}

func (Platform) Send(context.Context, contract.ConnectorRequest) (string, error) {
	return "", ErrNoMessages
}
func (Platform) Edit(context.Context, contract.ConnectorRequest) error   { return ErrNoMessages }
func (Platform) Typing(context.Context, contract.ConnectorRequest) error { return nil }

// Me accepts a key written as KeyID:Secret and refuses anything else. It
// makes no request.
func (Platform) Me(_ context.Context, token string) (connector.Bot, error) {
	if _, err := napi.ParseKey(token); err != nil {
		return connector.Bot{}, connector.ErrUnauthorized
	}
	return connector.Bot{ID: "nfon", Username: "NFON Service Portal API key"}, nil
}
