// Package metrics defines the Prometheus metrics exposed by the user API.
package metrics

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	HTTPRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "user_api_http_requests_total",
		Help: "Total number of HTTP requests handled by the user API.",
	}, []string{"method", "route", "status"})

	HTTPRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "user_api_http_request_duration_seconds",
		Help:    "HTTP request latency in seconds.",
		Buckets: prometheus.DefBuckets,
	}, []string{"method", "route", "status"})

	HTTPRequestsInFlight = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "user_api_http_requests_in_flight",
		Help: "Number of HTTP requests currently being served.",
	})

	UsersTotal = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "user_api_users_total",
		Help: "Number of users currently stored in the database.",
	})

	BuildInfo = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "user_api_info",
		Help: "Build information about the user API.",
	}, []string{"version"})
)

// RegisterDBPoolStats exposes pgxpool connection statistics as gauges that are
// evaluated lazily on every scrape.
func RegisterDBPoolStats(pool *pgxpool.Pool) {
	promauto.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "user_api_db_pool_acquired_connections",
		Help: "Number of database connections currently acquired from the pool.",
	}, func() float64 { return float64(pool.Stat().AcquiredConns()) })

	promauto.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "user_api_db_pool_idle_connections",
		Help: "Number of idle database connections in the pool.",
	}, func() float64 { return float64(pool.Stat().IdleConns()) })

	promauto.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "user_api_db_pool_total_connections",
		Help: "Total number of open database connections in the pool.",
	}, func() float64 { return float64(pool.Stat().TotalConns()) })

	promauto.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "user_api_db_pool_max_connections",
		Help: "Configured maximum number of database connections in the pool.",
	}, func() float64 { return float64(pool.Stat().MaxConns()) })
}
