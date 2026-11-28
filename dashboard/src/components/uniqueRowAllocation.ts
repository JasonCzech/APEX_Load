import type { ScriptParameterDefinition } from '../types/scripts'
import { canonicalParameterType } from './dslParameterCatalog'

type AllocationFields = Pick<ScriptParameterDefinition, 'type' | 'selection' | 'auto_allocate' | 'block_size' | 'value_for_each_vuser'>

/**
 * Mirrors the engine's rule (dsl.AutoAllocatesUniqueRows): a unique file or
 * list parameter without a block size gets an automatically sized block of rows
 * per virtual user, as VuGen's default does, exactly as auto_allocate asks.
 */
export function autoAllocatesUniqueRows(parameter: AllocationFields): boolean {
  const paramType = canonicalParameterType(parameter.type) || 'list'
  if (paramType !== 'file' && paramType !== 'list') return false
  if (parameter.auto_allocate) return true
  return parameter.selection === 'unique' && (parameter.block_size ?? 0) <= 0 && !parameter.value_for_each_vuser
}

/**
 * Reports whether a unique parameter reserves a contiguous per-VUser block of
 * rows or numbers for the whole run (either explicitly via block_size or via
 * auto-allocation). Mirrors dsl.AllocatesUniqueRows and CompileParameterAllocation.
 */
export function allocatesUniqueRows(parameter: AllocationFields): boolean {
  const paramType = canonicalParameterType(parameter.type) || 'list'
  if (paramType === 'counter') {
    return parameter.selection === 'unique'
  }
  if (paramType !== 'file' && paramType !== 'list') {
    return false
  }
  return parameter.selection === 'unique' && ((parameter.block_size ?? 0) > 0 || autoAllocatesUniqueRows(parameter))
}
