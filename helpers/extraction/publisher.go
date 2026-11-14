// Package extraction publishes extraction jobs to RabbitMQ (PRD §10.4).
//
// It uses amqp091-go (the client go-helper's rabbitmq package wraps) directly:
// the api must start and keep serving while RabbitMQ is down (uploads are
// stored first and the sweeper re-publishes them), and jobs are sent as
// persistent messages with publisher confirms, which go-helper's publisher
// does not offer.
package extraction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

// QueueName is the durable job queue. The worker declares the same queue (no
// arguments) plus its .retry and .dlq queues.
const QueueName = "invoice-extraction"

const (
	ReasonUpload  = "upload"
	ReasonResend  = "resend"
	ReasonReplace = "replace"
)

// Job is the message body. No PDF bytes go on the queue.
type Job struct {
	JobID        string `json:"job_id"`
	InvoiceID    uint64 `json:"invoice_id"`
	DocumentID   uint64 `json:"document_id"`
	Reason       string `json:"reason"`
	HasWatermark bool   `json:"has_watermark"`
}

func NewJob(invoiceID, documentID uint64, reason string, hasWatermark bool) Job {
	return Job{
		JobID:        uuid.NewString(),
		InvoiceID:    invoiceID,
		DocumentID:   documentID,
		Reason:       reason,
		HasWatermark: hasWatermark,
	}
}

type Publisher interface {
	Publish(ctx context.Context, job Job) error
}

type rabbitPublisher struct {
	mu   sync.Mutex
	url  string
	conn *amqp.Connection
	ch   *amqp.Channel
	conf chan amqp.Confirmation
}

var (
	defaultPublisher Publisher
	defaultOnce      sync.Once
)

// Default returns the process-wide publisher, configured from RABBIT_* env.
// It connects lazily, so the api starts while RabbitMQ is unavailable.
func Default() Publisher {
	defaultOnce.Do(func() {
		u := url.URL{
			Scheme: "amqp",
			User:   url.UserPassword(os.Getenv("RABBIT_USER"), os.Getenv("RABBIT_PASSWORD")),
			Host:   fmt.Sprintf("%s:%s", os.Getenv("RABBIT_HOST"), os.Getenv("RABBIT_PORT")),
			Path:   "/",
		}
		defaultPublisher = &rabbitPublisher{url: u.String()}
	})
	return defaultPublisher
}

// SetDefault replaces the publisher (tests).
func SetDefault(p Publisher) {
	defaultOnce.Do(func() {})
	defaultPublisher = p
}

func (p *rabbitPublisher) connect() error {
	if p.conn != nil && !p.conn.IsClosed() && p.ch != nil && !p.ch.IsClosed() {
		return nil
	}
	p.close()

	conn, err := amqp.DialConfig(p.url, amqp.Config{Heartbeat: 10 * time.Second, Dial: amqp.DefaultDial(5 * time.Second)})
	if err != nil {
		return err
	}
	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return err
	}
	if _, err := ch.QueueDeclare(QueueName, true, false, false, false, nil); err != nil {
		_ = conn.Close()
		return err
	}
	if err := ch.Confirm(false); err != nil {
		_ = conn.Close()
		return err
	}
	p.conn, p.ch = conn, ch
	p.conf = ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	return nil
}

func (p *rabbitPublisher) close() {
	if p.ch != nil {
		_ = p.ch.Close()
	}
	if p.conn != nil {
		_ = p.conn.Close()
	}
	p.ch, p.conn, p.conf = nil, nil, nil
}

// Publish sends one persistent job and waits for the broker's confirmation.
func (p *rabbitPublisher) Publish(ctx context.Context, job Job) error {
	body, err := json.Marshal(job)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.connect(); err != nil {
		return fmt.Errorf("rabbitmq connect: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	err = p.ch.PublishWithContext(ctx, "", QueueName, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    job.JobID,
		Timestamp:    time.Now(),
		AppId:        "pdf-invoices-api",
		Headers:      amqp.Table{"x-attempt": int32(1)},
		Body:         body,
	})
	if err != nil {
		p.close()
		return fmt.Errorf("rabbitmq publish: %w", err)
	}

	select {
	case c, ok := <-p.conf:
		if !ok {
			p.close()
			return errors.New("rabbitmq publish: channel closed before confirmation")
		}
		if !c.Ack {
			return errors.New("rabbitmq publish: broker nacked the message")
		}
	case <-ctx.Done():
		p.close()
		return fmt.Errorf("rabbitmq publish: %w", ctx.Err())
	}

	log.Printf("extraction job published: job=%s invoice=%d document=%d reason=%s", job.JobID, job.InvoiceID, job.DocumentID, job.Reason)
	return nil
}
