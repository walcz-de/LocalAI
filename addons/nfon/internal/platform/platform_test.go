// SPDX-License-Identifier: MIT
package platform_test

import (
	"context"
	"testing"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/addons/nfon/internal/platform"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestPlatform(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "NFON add-on connector route")
}

var _ = Describe("the connector route", func() {
	serve := func(token, op string) contract.ConnectorResponse {
		out, err := connector.Serve(context.Background(), platform.Platform{}, contract.ConnectorRequest{Op: op, Kind: "nfon", Token: token})
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	It("accepts a key written as KeyID:Secret on me without making a request", func() {
		Expect(serve("0f2c8a4e-1b3d:geheim", contract.ConnectorOpMe).Error).To(BeNil())
	})
	It("refuses a key that is not KeyID:Secret", func() {
		for _, k := range []string{"nur-die-id", "id:", ":secret", "a b:c", `a"b:c`} {
			out := serve(k, contract.ConnectorOpMe)
			Expect(out.Error).NotTo(BeNil(), k)
			Expect(out.Error.Code).To(Equal(contract.ConnectorUnauthorized))
		}
	})
	It("polls without messages and sends nothing", func() {
		Expect(serve("id:s", contract.ConnectorOpPoll).Updates).To(BeEmpty())
		out, err := connector.Serve(context.Background(), platform.Platform{}, contract.ConnectorRequest{Op: contract.ConnectorOpSend, Kind: "nfon", Token: "id:s", Chat: "c", Text: "hi"})
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Error).NotTo(BeNil())
	})
})
