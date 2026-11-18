package importreview

import (
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/contentcontract"
)

// StripImportDataPoolLinkWrite removes an import operation's record of the
// data pool links it wrote, server-owned state no client supplies or sees.
func StripImportDataPoolLinkWrite(script *dsl.Script) {
	if script == nil || script.Metadata == nil || script.Metadata.Import == nil ||
		script.Metadata.Import.Preserved == nil {
		return
	}
	delete(script.Metadata.Import.Preserved, contentcontract.ImportDataPoolLinkWriteMetadataKey)
}

func StripProtectedImportSourceCommitFence(script *dsl.Script) {
	if script == nil || script.Metadata == nil || script.Metadata.Import == nil ||
		script.Metadata.Import.Preserved == nil {
		return
	}
	delete(script.Metadata.Import.Preserved, contentcontract.ImportSourceCommitFenceMetadataKey)
}
