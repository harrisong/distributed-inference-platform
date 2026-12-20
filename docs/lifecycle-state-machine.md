# Worker lifecycle

Startup → listening → registered and routable. Registration failure terminates the worker. Re-registration with the same ID updates its model and address without creating another slot. A stopped worker remains registered: calls assigned to it fail until it is replaced or the gateway restarts. Gateway restart clears the registry; restart workers to register again.

Heartbeat-based health, suspect/unhealthy states, drain and deregistration are planned rather than implemented.
