// SPDX-License-Identifier: MIT

// Command nfon is the executable of the NFON add-on. It reads the Nia
// FrontDesk assistants of an NFON cloud PBX for the chats and the agents, and
// changes the knowledge, greeting or description of one when a person confirms
// that change, with an API key of the NFON Service Portal API that the host
// keeps for the person and hands over with each call. The journal of changes
// lives in the data directory of the add-on. The add-on stores no key and talks to no
// server but the NFON Service Portal API.
package main

import (
	"context"
	"os"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/addons/nfon/internal/napi"
	"github.com/mudler/LocalAI/addons/nfon/internal/platform"
	"github.com/mudler/LocalAI/addons/nfon/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

type runtime struct {
	*tools.Runtime
	platform platform.Platform
}

func (r runtime) Connector(ctx context.Context, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	return connector.Serve(ctx, r.platform, req)
}

func main() {
	os.Exit(protocol.Run(os.Args, func(st protocol.Startup) contract.Runtime {
		return runtime{Runtime: tools.New(napi.New()).WithDataDir(st.DataDir)}
	}))
}
