package middleware

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"go.dfds.cloud/orchestrator"
	"sync"
	"testing"
)

func newTestOrchestrator(t *testing.T) *orchestrator.Orchestrator {
	t.Helper()
	registerer := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	t.Cleanup(func() { prometheus.DefaultRegisterer = registerer })
	return orchestrator.NewOrchestrator(context.Background(), &sync.WaitGroup{}, "test")
}

func TestAddOrchestrator(t *testing.T) {
	orc := newTestOrchestrator(t)

	f := AddOrchestrator(orc)
	assert.NotNil(t, f)

	gCtx := &gin.Context{}
	f(gCtx)

	assert.NotNil(t, gCtx.Keys["orchestrator"])
}

func TestGetOrchestrator(t *testing.T) {
	orc := newTestOrchestrator(t)

	f := AddOrchestrator(orc)
	assert.NotNil(t, f)

	gCtx := &gin.Context{}
	f(gCtx)
	assert.NotNil(t, gCtx.Keys["orchestrator"])

	gOrc := GetOrchestrator(gCtx)
	assert.NotNil(t, gOrc)
	assert.Same(t, orc, gOrc)
}
