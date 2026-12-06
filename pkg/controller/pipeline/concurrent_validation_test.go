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

package pipeline

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/rendercontext"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/validation"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/dataplanetest"
	"github.com/haproxy-haptic/HAPTIC/pkg/stores"
)

const haproxyAlert = "parsing [haproxy.cfg:5] : unknown keyword 'invalid_directive' in 'defaults' section"

// funcOutputValidator is a rendered-output validator backed by a function.
type funcOutputValidator func(ctx context.Context) ([]string, error)

func (f funcOutputValidator) ValidateRenderedOutput(ctx context.Context, _ *PipelineResult) ([]string, error) {
	return f(ctx)
}

func installHAProxyCheck(t *testing.T, check func(ctx context.Context) ([]byte, error)) {
	t.Helper()
	t.Cleanup(dataplanetest.InstallFakeHAProxy(dataplanetest.WithCheckContext(
		func(ctx context.Context, _ string, _ []string) ([]byte, error) { return check(ctx) })))
}

func refusal() ([]byte, error) {
	return []byte("[ALERT]    (1) : config : " + haproxyAlert + "\n" +
		"[ALERT]    (1) : config : fatal errors found in configuration.\n"), errors.New("exit status 1")
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func executeConcurrentChecks(t *testing.T, external RenderedOutputValidator) *validation.ValidationResult {
	t.Helper()
	p := createTestPipeline(t, testutil.MinimalHAProxyConfig)
	p.outputValidator = external
	_, result, err := p.ExecuteWithResult(context.Background(),
		&mockStoreProvider{storeMap: map[string]stores.Store{}}, rendercontext.RenderModeAdmission)
	require.NoError(t, err)
	require.NotNil(t, result)
	return result
}

// Each check waits for the other to start, so the pipeline only passes when
// both are in flight at the same time.
func TestPipeline_ChecksRunConcurrently(t *testing.T) {
	haproxyStarted := make(chan struct{})
	externalStarted := make(chan struct{})
	installHAProxyCheck(t, func(ctx context.Context) ([]byte, error) {
		close(haproxyStarted)
		select {
		case <-externalStarted:
			return nil, nil
		case <-time.After(5 * time.Second):
			return nil, errors.New("rendered-output validators did not start while haproxy -c ran")
		}
	})

	result := executeConcurrentChecks(t, funcOutputValidator(func(context.Context) ([]string, error) {
		close(externalStarted)
		select {
		case <-haproxyStarted:
			return []string{"advisory"}, nil
		case <-time.After(5 * time.Second):
			return nil, errors.New("haproxy -c did not start while the rendered-output validators ran")
		}
	}))

	require.True(t, result.Valid, "%v", result.Error)
	assert.Equal(t, []string{"advisory"}, result.Warnings)
}

func TestPipeline_ValidationTakesTheLongerCheckNotTheSum(t *testing.T) {
	const checkTime = 300 * time.Millisecond
	installHAProxyCheck(t, func(ctx context.Context) ([]byte, error) {
		return nil, sleepCtx(ctx, checkTime)
	})

	result := executeConcurrentChecks(t, funcOutputValidator(func(ctx context.Context) ([]string, error) {
		return nil, sleepCtx(ctx, checkTime)
	}))

	require.True(t, result.Valid, "%v", result.Error)
	assert.GreaterOrEqual(t, result.DurationMs, checkTime.Milliseconds())
	assert.Less(t, result.DurationMs, (2*checkTime - checkTime/3).Milliseconds(),
		"validation took about the sum of both checks")
}

// When both checks fail, HAProxy's verdict is reported whichever finishes first.
func TestPipeline_BothChecksFailReportsHAProxy(t *testing.T) {
	externalErr := errors.New("payload rejected")
	tests := map[string]struct {
		haproxy  func(externalDone <-chan struct{}) func(ctx context.Context) ([]byte, error)
		external func(externalDone chan<- struct{}) funcOutputValidator
	}{
		"external fails first": {
			haproxy: func(externalDone <-chan struct{}) func(ctx context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) {
					<-externalDone
					return refusal()
				}
			},
			external: func(externalDone chan<- struct{}) funcOutputValidator {
				return func(context.Context) ([]string, error) {
					defer close(externalDone)
					return []string{"advisory"}, externalErr
				}
			},
		},
		"haproxy fails first": {
			haproxy: func(<-chan struct{}) func(ctx context.Context) ([]byte, error) {
				return func(context.Context) ([]byte, error) { return refusal() }
			},
			external: func(externalDone chan<- struct{}) funcOutputValidator {
				return func(ctx context.Context) ([]string, error) {
					defer close(externalDone)
					<-ctx.Done()
					return []string{"advisory"}, externalErr
				}
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			for range 20 {
				externalDone := make(chan struct{})
				installHAProxyCheck(t, tt.haproxy(externalDone))

				result := executeConcurrentChecks(t, tt.external(externalDone))

				require.False(t, result.Valid)
				assert.Equal(t, "semantic", result.Phase)
				require.ErrorIs(t, result.Error, dataplane.ErrHAProxyRefused)
				assert.ErrorContains(t, result.Error, "invalid_directive")
				assert.NotErrorIs(t, result.Error, externalErr)
				assert.Empty(t, result.Warnings, "a refused config reports no external warnings")
			}
		})
	}
}

// A refused config cancels the rendered-output validators and waits for them
// to return before the pipeline does.
func TestPipeline_RefusalCancelsExternalValidation(t *testing.T) {
	installHAProxyCheck(t, func(context.Context) ([]byte, error) { return refusal() })
	var externalCause atomic.Pointer[error]
	var externalReturned atomic.Bool

	ctx := context.Background()
	p := createTestPipeline(t, testutil.MinimalHAProxyConfig)
	p.outputValidator = funcOutputValidator(func(ctx context.Context) ([]string, error) {
		<-ctx.Done()
		cause := context.Cause(ctx)
		externalCause.Store(&cause)
		time.Sleep(20 * time.Millisecond)
		externalReturned.Store(true)
		return nil, cause
	})

	_, result, err := p.ExecuteWithResult(ctx,
		&mockStoreProvider{storeMap: map[string]stores.Store{}}, rendercontext.RenderModeAdmission)

	require.NoError(t, err, "a refusal is a verdict, not a cancellation")
	require.False(t, result.Valid)
	require.ErrorIs(t, result.Error, dataplane.ErrHAProxyRefused)
	assert.True(t, externalReturned.Load(), "the pipeline returned before the external validators did")
	require.NotNil(t, externalCause.Load())
	assert.ErrorIs(t, *externalCause.Load(), errHAProxyCheckFailed)
	assert.NoError(t, context.Cause(ctx), "only the external validators' context is cancelled")
}

// An external failure never cuts HAProxy's check short: its verdict comes first.
func TestPipeline_ExternalFailureWaitsForHAProxy(t *testing.T) {
	var haproxyCancelled atomic.Bool
	installHAProxyCheck(t, func(ctx context.Context) ([]byte, error) {
		if err := sleepCtx(ctx, 100*time.Millisecond); err != nil {
			haproxyCancelled.Store(true)
			return nil, err
		}
		return refusal()
	})

	result := executeConcurrentChecks(t, funcOutputValidator(func(context.Context) ([]string, error) {
		return nil, errors.New("payload rejected")
	}))

	assert.False(t, haproxyCancelled.Load())
	require.False(t, result.Valid)
	assert.Equal(t, "semantic", result.Phase)
	assert.ErrorIs(t, result.Error, dataplane.ErrHAProxyRefused)
}

func TestPipeline_ExternalFailureAfterHAProxyPasses(t *testing.T) {
	installHAProxyCheck(t, func(ctx context.Context) ([]byte, error) {
		return nil, sleepCtx(ctx, 50*time.Millisecond)
	})

	result := executeConcurrentChecks(t, funcOutputValidator(func(context.Context) ([]string, error) {
		return []string{"advisory"}, errors.New("payload rejected")
	}))

	require.False(t, result.Valid)
	assert.Equal(t, "external", result.Phase)
	assert.ErrorContains(t, result.Error, "payload rejected")
	assert.Equal(t, []string{"advisory"}, result.Warnings)
}

// A cancellation while both checks are in flight is reported in the external
// phase, whichever check notices it.
func TestPipeline_CancellationDuringConcurrentChecks(t *testing.T) {
	authorityErr := errors.New("admission authority expired")
	for _, cancelFrom := range []string{"haproxy", "external"} {
		t.Run(cancelFrom, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			installHAProxyCheck(t, func(ctx context.Context) ([]byte, error) {
				if cancelFrom == "haproxy" {
					cancel(authorityErr)
				}
				<-ctx.Done()
				return nil, context.Cause(ctx)
			})
			p := createTestPipeline(t, testutil.MinimalHAProxyConfig)
			p.outputValidator = funcOutputValidator(func(ctx context.Context) ([]string, error) {
				if cancelFrom == "external" {
					cancel(authorityErr)
				}
				<-ctx.Done()
				return nil, context.Cause(ctx)
			})

			result, validationResult, err := p.ExecuteWithResult(ctx,
				&mockStoreProvider{storeMap: map[string]stores.Store{}}, rendercontext.RenderModeAdmission)

			assert.Nil(t, result)
			assert.Nil(t, validationResult)
			require.ErrorIs(t, err, authorityErr)
			pipelineErr, ok := errors.AsType[*PipelineError](err)
			require.True(t, ok)
			assert.Equal(t, PhaseValidation, pipelineErr.Phase)
			assert.Equal(t, "external", pipelineErr.ValidationPhase)
		})
	}
}

// A panicking validator panics the caller, as it did when it ran inline.
func TestPipeline_ExternalValidatorPanicReachesTheCaller(t *testing.T) {
	p := createTestPipeline(t, testutil.MinimalHAProxyConfig)
	p.outputValidator = funcOutputValidator(func(context.Context) ([]string, error) {
		panic("validator bug")
	})

	assert.PanicsWithValue(t, "validator bug", func() {
		_, _, _ = p.ExecuteWithResult(context.Background(),
			&mockStoreProvider{storeMap: map[string]stores.Store{}}, rendercontext.RenderModeAdmission)
	})
}
