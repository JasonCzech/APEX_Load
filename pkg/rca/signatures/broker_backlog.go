package signatures

// BrokerBacklog: messages piled up in a queue, so each waited longer before it
// was consumed. Only the queue's own depth shows that: consumers falling behind
// more messages arriving or older ones waiting add to it and say nothing alone.
var BrokerBacklog = Signature{
	Name:          "broker_backlog",
	Title:         "Broker backlog",
	Required:      []string{KindQueueDepth},
	Principal:     KindQueueDepth,
	Indicators:    []Indicator{{KindQueueDepth, Increase}, {KindConsumerLag, Increase}, {KindArrivalRate, Increase}, {KindResidenceTime, Increase}},
	Symptoms:      []string{KindLatency, KindThroughput},
	Competing:     []string{"consumer_lag", "rebalance", "dead_letters"},
	Falsification: "the queue's depth drains or stays flat while the symptom holds",
	Disproof:      disproveBacklog,
}
