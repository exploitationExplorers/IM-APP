package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func (p *APNsService) stream() string {
	sum := sha256.Sum256([]byte(p.config.Topic + ":" + p.config.Environment))
	return "push:apns:v1:queue:" + hex.EncodeToString(sum[:])
}

const apnsQueueGroup = "delivery"
const apnsEnqueue = `
if redis.call('XLEN', KEYS[1]) >= 100000 then return redis.error_reply('APNs queue full') end
return redis.call('XADD', KEYS[1], '*', 'message', ARGV[1], 'queuedAt', ARGV[2])`

// Dispatch durably queues one job per recipient. Webhook retries may repeat a
// job, but the per-device message claim in deliver prevents duplicate alerts.
func (p *APNsService) Dispatch(ctx context.Context, message PushMessage) error {
	if message.ClientMsgID == "" || message.ConversationID == "" {
		return nil
	}
	recipients := message.RecvOpenIMIDs
	for _, recipient := range recipients {
		message.RecvOpenIMIDs = []string{recipient}
		raw, err := json.Marshal(message)
		if err != nil {
			return err
		}
		if err := p.redis.Eval(ctx, apnsEnqueue, []string{p.stream()}, string(raw), time.Now().Unix()).Err(); err != nil {
			return err
		}
	}
	return nil
}

// Start runs four bounded consumers; unacknowledged jobs survive server restarts.
// Redis 6.2+ is required for XAUTOCLAIM. Redis persistence must be enabled.
func (p *APNsService) Start(ctx context.Context) error {
	if err := p.redis.XGroupCreateMkStream(ctx, p.stream(), apnsQueueGroup, "0").Err(); err != nil && err.Error() != "BUSYGROUP Consumer Group name already exists" {
		return err
	}
	for i := 0; i < 4; i++ {
		go p.consume(ctx, uuid.NewString())
	}
	return nil
}
func (p *APNsService) consume(ctx context.Context, consumer string) {
	cursor := "0-0"
	for ctx.Err() == nil {
		messages, next, err := p.redis.XAutoClaim(ctx, &redis.XAutoClaimArgs{Stream: p.stream(), Group: apnsQueueGroup, Consumer: consumer, MinIdle: time.Minute, Start: cursor, Count: 1}).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			log.Print("APNs queue recovery unavailable")
			if !pushBackoff(ctx) {
				return
			}
			continue
		}
		if next != "" {
			cursor = next
		}
		if len(messages) == 0 {
			streams, err := p.redis.XReadGroup(ctx, &redis.XReadGroupArgs{Group: apnsQueueGroup, Consumer: consumer, Streams: []string{p.stream(), ">"}, Count: 1, Block: time.Second}).Result()
			if err != nil {
				if !errors.Is(err, redis.Nil) && ctx.Err() == nil {
					log.Print("APNs queue read unavailable")
					if !pushBackoff(ctx) {
						return
					}
				}
				continue
			}
			for _, stream := range streams {
				messages = append(messages, stream.Messages...)
			}
		}
		for _, job := range messages {
			p.process(ctx, job)
		}
	}
}
func pushBackoff(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func (p *APNsService) process(ctx context.Context, job redis.XMessage) {
	var message PushMessage
	raw, ok := job.Values["message"].(string)
	expired := true
	if queued, ok := job.Values["queuedAt"].(string); ok {
		if timestamp, err := strconv.ParseInt(queued, 10, 64); err == nil {
			expired = time.Now().Unix()-timestamp > 3600
		}
	}
	if ok && !expired && json.Unmarshal([]byte(raw), &message) == nil {
		delivery, cancel := context.WithTimeout(ctx, 25*time.Second)
		err := p.deliver(delivery, message)
		cancel()
		if err != nil {
			log.Printf("APNs delivery incomplete: %v", err)
			return
		}
	}
	// One group only. ACK and delete in a transaction so completed jobs do not accumulate.
	_, err := p.redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.XAck(ctx, p.stream(), apnsQueueGroup, job.ID)
		pipe.XDel(ctx, p.stream(), job.ID)
		return nil
	})
	if err != nil && ctx.Err() == nil {
		log.Print("APNs queue acknowledgement failed")
	}
}
