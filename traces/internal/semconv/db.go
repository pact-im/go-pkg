package semconv

// Database OpenTelemetry semantic convention attribute keys.
const (
	AttrDBSystemName           = "db.system.name"
	AttrDBNamespace            = "db.namespace"
	AttrDBOperationName        = "db.operation.name"
	AttrDBQueryText            = "db.query.text"
	AttrDBQuerySummary         = "db.query.summary"
	AttrDBCollectionName       = "db.collection.name"
	AttrDBOperationBatchSize   = "db.operation.batch.size"
	AttrDBResponseReturnedRows = "db.response.returned_rows"
	AttrDBResponseStatusCode   = "db.response.status_code"
)

// Database OpenTelemetry semantic convention values.
const (
	DBSystemPostgreSQL = "postgresql"
)
