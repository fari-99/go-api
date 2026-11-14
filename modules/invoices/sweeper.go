package invoices

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/go-redsync/redsync/v4"
	"github.com/spf13/cast"

	"go-api/helpers/extraction"
	"go-api/modules/configs"
	"go-api/modules/models"
)

// Sweeper re-publishes extraction jobs whose publish was lost (PRD §10.4,
// "no lost uploads"): files that stayed in `new` for a few minutes, and files
// stuck in `processing` far longer than any OCR run takes. Duplicate jobs are
// harmless: the worker drops stale ones and status changes are conditional.
// A redsync lock makes one api instance do it per round.
type Sweeper struct {
	DI           *configs.DI
	Publisher    func() extraction.Publisher
	Interval     time.Duration
	NewAfter     time.Duration
	StalledAfter time.Duration
}

func NewSweeper(di *configs.DI) *Sweeper {
	s := &Sweeper{
		DI:           di,
		Publisher:    extraction.Default,
		Interval:     time.Duration(cast.ToInt(os.Getenv("SWEEPER_INTERVAL_SECONDS"))) * time.Second,
		NewAfter:     time.Duration(cast.ToInt(os.Getenv("SWEEPER_NEW_AFTER_SECONDS"))) * time.Second,
		StalledAfter: time.Duration(cast.ToInt(os.Getenv("SWEEPER_PROCESSING_AFTER_MINUTES"))) * time.Minute,
	}
	if s.Interval <= 0 {
		s.Interval = time.Minute
	}
	if s.NewAfter <= 0 {
		s.NewAfter = 3 * time.Minute
	}
	if s.StalledAfter <= 0 {
		s.StalledAfter = 90 * time.Minute
	}
	return s
}

func (s *Sweeper) Run(ctx context.Context) {
	var rs *redsync.Redsync
	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("sweeper: redis lock unavailable (%v); running without a lock", r)
			}
		}()
		rs = configs.GetRedisLock()
	}()

	ticker := time.NewTicker(s.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if rs != nil {
			mutex := rs.NewMutex("lock:pdf-invoices:extraction-sweeper", redsync.WithTries(1), redsync.WithExpiry(s.Interval))
			if err := mutex.LockContext(ctx); err != nil {
				continue // another instance holds it this round
			}
			s.SweepOnce(ctx)
			_, _ = mutex.UnlockContext(ctx)
		} else {
			s.SweepOnce(ctx)
		}
	}
}

type sweepRow struct {
	ID           uint64 `gorm:"column:id"`
	Status       string `gorm:"column:status"`
	DocumentID   uint64 `gorm:"column:document_id"`
	Version      int    `gorm:"column:version"`
	HasWatermark bool   `gorm:"column:has_watermark"`
}

// SweepOnce re-publishes due jobs and returns how many were sent.
func (s *Sweeper) SweepOnce(ctx context.Context) int {
	now := time.Now()
	var rows []sweepRow
	err := s.DI.DB.WithContext(ctx).Table("invoices AS i").
		Select("i.id, i.status, d.id AS document_id, d.version, d.has_watermark").
		Joins("JOIN documents d ON d.id = i.current_document_id").
		Where("(i.status = ? AND i.updated_at < ?) OR (i.status = ? AND i.updated_at < ?)",
			models.StatusNew, now.Add(-s.NewAfter), models.StatusProcessing, now.Add(-s.StalledAfter)).
		Order("i.updated_at").Limit(500).Scan(&rows).Error
	if err != nil {
		log.Printf("sweeper: %v", err)
		return 0
	}

	sent := 0
	for _, r := range rows {
		reason := extraction.ReasonUpload
		switch {
		case r.Status == models.StatusProcessing:
			reason = extraction.ReasonResend
		case r.Version > 1:
			reason = extraction.ReasonReplace
		}
		if err := s.Publisher().Publish(ctx, extraction.NewJob(r.ID, r.DocumentID, reason, r.HasWatermark)); err != nil {
			log.Printf("sweeper: publish failed for invoice=%d: %v", r.ID, err)
			return sent
		}
		// Touch the row so the next round waits again before re-sending.
		s.DI.DB.WithContext(ctx).Exec("UPDATE invoices SET updated_at = now() WHERE id = ? AND status = ?", r.ID, r.Status)
		sent++
	}
	if sent > 0 {
		log.Printf("sweeper: re-published %d extraction job(s)", sent)
	}
	return sent
}
