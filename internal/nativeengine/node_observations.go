package nativeengine

import "time"

// Enrollment writes the first heartbeat in the same transaction. A service
// report or a metrics upload can update other clocks, but is not a heartbeat.
const nodeHeartbeat = `CASE WHEN n.management_mode IS DISTINCT FROM 'agentless'
 AND a.last_heartbeat_at BETWEEN a.enrolled_at AND now()+interval '30 seconds'
 THEN a.last_heartbeat_at END`

const nodeOnline = `coalesce(a.status='online' AND ` + nodeHeartbeat + `>=now()-interval '120 seconds',false)`

const agentStatusSQL = `CASE WHEN n.management_mode='agentless' THEN 'agentless'
 WHEN a.id IS NULL THEN 'not_installed'
 WHEN a.status='online' AND NOT ` + nodeOnline + ` THEN 'offline'
 ELSE coalesce(a.status,'offline') END`

// A single indexed lookup supplies both the current readings and any
// historical details in the directory. Do not mix values from different rows.
const nodeLatestMetric = ` LEFT JOIN LATERAL (
 SELECT m.*, ` + metricReceived + ` AS received_at FROM node_metrics m
 WHERE n.management_mode IS DISTINCT FROM 'agentless' AND m.node_id=n.id AND ` + currentMetric + `
 ORDER BY m.ts DESC,m.id DESC LIMIT 1
) m ON true `

const nodeMetricFresh = `m.ts>=now()-interval '15 minutes' AND m.received_at>=now()-interval '15 minutes'`

const nodeMetricColumns = validCPU + `,` + validMemory + `,` + validDisk + `,
 m.load_avg_1,nullif(m.uptime_seconds,0),m.ts,
 coalesce(` + nodeMetricFresh + `,false)`

type nodeReadings struct {
	cpu, memory, disk, load *float64
	uptime                  *int64
	measured                *time.Time
	fresh                   bool
}

func (m nodeReadings) publish(item map[string]any) {
	if m.measured != nil {
		item["metrics_at"] = m.measured
	}
	if !m.fresh {
		return
	}
	item["cpu_percent"] = m.cpu
	item["mem_percent"] = m.memory
	item["disk_percent"] = m.disk
	item["load_avg_1"] = m.load
	item["uptime_seconds"] = m.uptime
}

func (m nodeReadings) scoreValue(value *float64) float64 {
	if m.fresh && value != nil {
		return *value
	}
	return -1
}
