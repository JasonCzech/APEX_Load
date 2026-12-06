import { Component, type ReactNode } from 'react'

interface Props {
  /** Called once with what a Stage threw (a chunk that failed to load, a render error). */
  onError: (error: Error) => void
  children: ReactNode
}

/**
 * Keeps a block's Stage from taking the builder down: a Stage that throws, or
 * whose chunk fails to load, renders nothing and fails that block's capture,
 * which then falls back to its server section.
 */
export default class StageErrorBoundary extends Component<Props, { failed: boolean }> {
  state = { failed: false }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  componentDidCatch(error: unknown) {
    this.props.onError(error instanceof Error ? error : new Error('The card could not be drawn.'))
  }

  render() {
    return this.state.failed ? null : this.props.children
  }
}
