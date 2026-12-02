import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

const testDir = dirname(fileURLToPath(import.meta.url))
const monitorHeroSource = readFileSync(resolve(testDir, '../MonitorHero.vue'), 'utf8')
const monitorCardSource = readFileSync(resolve(testDir, '../MonitorCard.vue'), 'utf8')
const metricPairSource = readFileSync(resolve(testDir, '../MonitorMetricPair.vue'), 'utf8')
const availabilityRowSource = readFileSync(resolve(testDir, '../MonitorAvailabilityRow.vue'), 'utf8')
const timelineSource = readFileSync(resolve(testDir, '../MonitorTimeline.vue'), 'utf8')

describe('Channel status monitor responsive layout', () => {
  it('wraps the toolbar controls instead of overflowing the page frame', () => {
    expect(monitorHeroSource).toContain('min-w-0')
    expect(monitorHeroSource).toContain('max-w-full')
    expect(monitorHeroSource).toContain('min-w-[min(100%,theme(spacing.64))]')
  })

  it('allows card sections to shrink inside narrow grid columns', () => {
    expect(monitorCardSource).toContain('min-w-0')
    expect(monitorCardSource).toContain('overflow-hidden')
    expect(metricPairSource).toContain('minmax(0,1fr)')
    expect(availabilityRowSource).toContain('min-w-0')
    expect(timelineSource).toContain('min-w-0')
    expect(timelineSource).toContain('justify-end')
    expect(timelineSource).toContain('flex-shrink-0')
  })
})
