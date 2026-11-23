import { createContext, useContext, type HTMLAttributes, type ReactNode } from 'react'

type RuntimeSubheadingLevel = 'h4' | 'h5'

const RuntimeSubheadingContext = createContext<RuntimeSubheadingLevel>('h5')

export function RuntimeSubheadingProvider({ level, children }: { level: RuntimeSubheadingLevel; children: ReactNode }) {
  return <RuntimeSubheadingContext.Provider value={level}>{children}</RuntimeSubheadingContext.Provider>
}

export function RuntimeSectionHeading({ sub = false, children, ...props }: HTMLAttributes<HTMLHeadingElement> & { sub?: boolean }) {
  const level = useContext(RuntimeSubheadingContext)
  const Tag = sub ? (level === 'h4' ? 'h5' : 'h6') : level
  return <Tag {...props}>{children}</Tag>
}
