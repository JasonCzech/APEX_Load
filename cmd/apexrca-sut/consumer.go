package main

import (
	"context"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"go.opentelemetry.io/otel"
)

func startConsumer(ctx context.Context, a *app, _ *http.ServeMux, fail context.CancelCauseFunc) (func(), error) {
	admin, err := openKafka()
	if err != nil {
		return nil, err
	}
	err = retry(ctx, func(ctx context.Context) error { return createTopics(ctx, admin, fulfilTopic, doneTopic) })
	admin.Close()
	if err != nil {
		return nil, err
	}
	client, err := openKafka(kgo.ConsumerGroup(fulfilGroup), kgo.ConsumeTopics(fulfilTopic), kgo.DisableAutoCommit())
	if err != nil {
		return nil, err
	}
	handled := prometheus.NewCounter(prometheus.CounterOpts{Name: "messages_handled_total", Help: "Messages dealt with."})
	a.metrics.MustRegister(handled)
	go func() { fail(consume(ctx, a, client, handled)) }()
	return client.Close, nil
}

// consume deals with one message at a time and says when each is done.
func consume(ctx context.Context, a *app, client *kgo.Client, handled prometheus.Counter) error {
	tracer := otel.Tracer("apexrca-sut")
	for {
		fetches := client.PollRecords(ctx, 1)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, record := range fetches.Records() {
			spanCtx, span := tracer.Start(otel.GetTextMapPropagator().Extract(ctx, recordHeaders{record}), "fulfil")
			ok := sleep(ctx, milliseconds(a.faults.get(consumerDelayMS)))
			if ok {
				// What cannot be answered or committed comes again or times out at
				// its requester; the consumer goes on.
				step, cancel := context.WithTimeout(spanCtx, 10*time.Second)
				_ = client.ProduceSync(step, &kgo.Record{Topic: doneTopic, Key: record.Key}).FirstErr()
				_ = client.CommitRecords(step, record)
				cancel()
				handled.Inc()
			}
			span.End()
			if !ok {
				return ctx.Err()
			}
		}
	}
}

func createTopics(ctx context.Context, client *kgo.Client, names ...string) error {
	req := kmsg.NewPtrCreateTopicsRequest()
	req.TimeoutMillis = 5000
	for _, name := range names {
		topic := kmsg.NewCreateTopicsRequestTopic()
		topic.Topic, topic.NumPartitions, topic.ReplicationFactor = name, 1, 1
		req.Topics = append(req.Topics, topic)
	}
	resp, err := req.RequestWith(ctx, client)
	if err != nil {
		return err
	}
	for _, topic := range resp.Topics {
		if err := kerr.ErrorForCode(topic.ErrorCode); err != nil && err != kerr.TopicAlreadyExists {
			return err
		}
	}
	return nil
}
