package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
	"gorm.io/gorm"
	"teletransfer/internal/transfer"
)

type MonitorData struct {
	CPUPercent    float64 `json:"cpuPercent"`
	RAMUsed       uint64  `json:"ramUsed"`
	RAMTotal      uint64  `json:"ramTotal"`
	DiskUsed      uint64  `json:"diskUsed"`
	DiskTotal     uint64  `json:"diskTotal"`
	NetworkRx     uint64  `json:"networkRx"`
	NetworkTx     uint64  `json:"networkTx"`
	MonthlyRx     uint64  `json:"monthlyRx"`
	MonthlyTx     uint64  `json:"monthlyTx"`
	ActiveWorkers int     `json:"activeWorkers"`
}

type trafficRecord struct {
	Month string `gorm:"primaryKey"`
	RX    uint64
	TX    uint64
}

// RunMonitor samples system counters and records traffic while the service runs.
func (s *Server) RunMonitor(ctx context.Context, dataDir string) error {
	if err := s.db.AutoMigrate(&trafficRecord{}); err != nil {
		return err
	}
	if dataDir == "" {
		dataDir = "."
	}
	absolute, err := filepath.Abs(dataDir)
	if err == nil {
		dataDir = absolute
	}
	if _, err = os.Stat(dataDir); err != nil {
		dataDir = "."
	}
	var previousRx, previousTx uint64
	var previousTime time.Time
	month := time.Now().Format("2006-01")
	var record trafficRecord
	if err := s.db.First(&record, "month = ?", month).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		record = trafficRecord{Month: month}
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			if next := now.Format("2006-01"); next != month {
				month = next
				record = trafficRecord{Month: month}
			}
			m := MonitorData{MonthlyRx: record.RX, MonthlyTx: record.TX}
			if values, err := cpu.Percent(0, false); err == nil && len(values) > 0 {
				m.CPUPercent = values[0]
			}
			if v, err := mem.VirtualMemory(); err == nil {
				m.RAMUsed = v.Used
				m.RAMTotal = v.Total
			}
			if v, err := disk.Usage(dataDir); err == nil {
				m.DiskUsed = v.Used
				m.DiskTotal = v.Total
			}
			if values, err := net.IOCounters(false); err == nil && len(values) > 0 {
				rx, tx := values[0].BytesRecv, values[0].BytesSent
				if !previousTime.IsZero() && rx >= previousRx && tx >= previousTx {
					dr, dt := rx-previousRx, tx-previousTx
					seconds := now.Sub(previousTime).Seconds()
					if seconds > 0 {
						m.NetworkRx = uint64(float64(dr) / seconds)
						m.NetworkTx = uint64(float64(dt) / seconds)
					}
					record.RX += dr
					record.TX += dt
					m.MonthlyRx = record.RX
					m.MonthlyTx = record.TX
					if err := s.db.Save(&record).Error; err != nil {
						return err
					}
				}
				previousRx, previousTx, previousTime = rx, tx, now
			}
			var count int64
			s.db.Model(&transfer.Task{}).Where("status IN ?", []string{"PREPARING", "TRANSFERRING", "FINALIZING"}).Count(&count)
			m.ActiveWorkers = int(count)
			s.monitorMu.Lock()
			s.metrics = m
			s.monitorMu.Unlock()
		}
	}
}

func (s *Server) monitorData() MonitorData {
	s.monitorMu.RLock()
	defer s.monitorMu.RUnlock()
	return s.metrics
}
