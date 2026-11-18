// Package contentcontract holds wire metadata shared by content persistence and projections.
package contentcontract

// ImportSourceCommitFenceMetadataKey marks an imported candidate whose source
// publication has not yet completed. It is never part of a disclosure projection.
const ImportSourceCommitFenceMetadataKey = "protected_source_commit_fence_v1"

// ImportDataPoolLinkWriteMetadataKey records, on a script an import operation
// wrote, that operation's digest of the data pool links it wrote: the proof a
// retry of the operation needs before restoring them. It is server-owned and
// never part of a disclosure projection.
const ImportDataPoolLinkWriteMetadataKey = "import_data_pool_link_write"
