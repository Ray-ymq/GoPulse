import styles from './community.module.css'
export function cx(value: string | undefined): string {
  return (
    value
      ?.split(/\s+/)
      .map((name) => styles[name] ?? name)
      .join(' ') ?? ''
  )
}
