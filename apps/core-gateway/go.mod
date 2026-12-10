module github.com/SolidStateNetwork/Synapse/apps/core-gateway

go 1.27.5

require (
	github.com/SolidStateNetwork/Synapse v0.0.0
	github.com/SolidStateNetwork/Synapse/proto v0.0.0
	github.com/hashicorp/yamux v0.1.2
)

replace (
	github.com/SolidStateNetwork/Synapse => ../..
	github.com/SolidStateNetwork/Synapse/agents/axon => ../../agents/axon
	github.com/SolidStateNetwork/Synapse/proto => ../../proto
)
