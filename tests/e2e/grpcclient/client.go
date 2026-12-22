// Copyright 2025 Philipp Hossner
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build e2e

// Package grpcclient is the e2e suite's TLS-aware gRPC client for
// exercising GRPCRoute traffic against the chart's HTTPS+ALPN-h2
// listeners. Mirrors the SNI-rewriting trick that httpclient uses for
// HTTPS so the wire connection lands on the kind NodePort while the TLS
// handshake carries the test-supplied SNI/authority — equivalent to
// `grpcurl -authority <host> -insecure-skipverify <nodeport>`.
package grpcclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"

	"github.com/haproxy-haptic/HAPTIC/tests/e2e/e2ecluster"
)

// Client is a TLS-aware gRPC dialer for the e2e suite. Construct with
// New(t) and call Dial(ctx, host) to get a *grpc.ClientConn whose TLS
// handshake carries `host` as the SNI / authority.
type Client struct {
	t         *testing.T
	httpsPort int
	nodeIP    string
	caBundle  *x509.CertPool // nil → InsecureSkipVerify (test-only default)
}

// New constructs a client targeting the suite's selected cluster.
func New(t *testing.T) *Client {
	t.Helper()
	endpoint, err := e2ecluster.ResolveTrafficEndpoint()
	if err != nil {
		t.Fatalf("resolve node IP: %v", err)
	}
	return &Client{t: t, httpsPort: endpoint.HTTPSPort, nodeIP: endpoint.Host}
}

// ForForwarded returns a Client targeting a local kubectl port-forward
// tunnel (127.0.0.1:<httpsPort>) instead of the shared kind NodePort.
// Per-Gateway Services aren't reachable via the shared NodePorts — see
// tests/e2e.ForwardGateway for the tunnel side.
func ForForwarded(t *testing.T, httpsPort int) *Client {
	t.Helper()
	return &Client{t: t, httpsPort: httpsPort, nodeIP: "127.0.0.1"}
}

// Dial opens a TLS-protected gRPC connection to the kind NodePort whose
// TLS handshake carries `host` as both SNI and HTTP/2 :authority. The
// caller owns the *grpc.ClientConn and is responsible for Close().
func (c *Client) Dial(ctx context.Context, host string) (*grpc.ClientConn, error) {
	tlsCfg := buildTLSConfig(host, c.caBundle)
	target := c.nodeIP + ":" + strconv.Itoa(c.httpsPort)
	dialer := &net.Dialer{}
	conn, err := grpc.NewClient("passthrough:///"+target,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		grpc.WithAuthority(host),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", target)
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("create gRPC client %q (host=%s): %w", target, host, err)
	}
	if err := waitForConnection(ctx, conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("connect gRPC client %q (host=%s): %w", target, host, err)
	}
	return conn, nil
}

func waitForConnection(ctx context.Context, conn *grpc.ClientConn) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state := conn.GetState()
		if state == connectivity.Ready {
			return nil
		}
		if state == connectivity.Shutdown {
			return errors.New("gRPC client is shut down")
		}
		conn.Connect()
		if !conn.WaitForStateChange(ctx, state) {
			return ctx.Err()
		}
	}
}

// buildTLSConfig assembles the test dialer's *tls.Config. When
// caBundle is nil, the dialer skips chain verification — appropriate
// for routing tests against self-signed test certs (chart-side cert
// chain validation is exercised by other e2e tests).
func buildTLSConfig(host string, caBundle *x509.CertPool) *tls.Config {
	cfg := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"h2"},
	}
	if caBundle != nil {
		cfg.RootCAs = caBundle
	} else {
		// Test-only: routing tests use self-signed certs and don't
		// assert on the chain. The chart's chain-validation behaviour
		// is exercised by separate e2e tests with WithCA().
		cfg.InsecureSkipVerify = true // #nosec G402 -- test-only default for self-signed fixtures
	}
	return cfg
}
