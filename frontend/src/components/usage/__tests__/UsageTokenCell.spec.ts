import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'

import enLocale from '@/i18n/locales/en'
import zhLocale from '@/i18n/locales/zh'
import UsageTokenCell from '../UsageTokenCell.vue'

const originalInnerWidthDescriptor = Object.getOwnPropertyDescriptor(window, 'innerWidth')

function restoreWindowDescriptor(property: 'innerWidth', descriptor?: PropertyDescriptor) {
  if (descriptor) {
    Object.defineProperty(window, property, descriptor)
    return
  }
  delete (window as any)[property]
}

function baseRow() {
  return {
    input_tokens: 160,
    output_tokens: 1756,
    cache_creation_tokens: 0,
    cache_read_tokens: 32,
    thinking_tokens: 0,
    cache_creation_5m_tokens: 0,
    cache_creation_1h_tokens: 0,
    cache_ttl_overridden: false,
    image_count: 1,
    image_size: '2K',
    billing_mode: 'image',
    upstream_endpoint: '/v1/responses',
    image_output_tokens: 1756,
  }
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  const messages: Record<string, string> = {
    'usage.imageUnit': '张',
    'usage.inputImageCount': '输入图片数量',
    'usage.inputFileCount': '输入文件数量',
    'usage.fileCountUnit': '个',
    'usage.cacheRead': 'Cache Read',
    'usage.cacheWrite': 'Cache Write',
    'usage.tokenDetails': 'Token Breakdown',
    'usage.cacheDetails': 'Cache Breakdown',
    'usage.outputTextTokens': 'Output Text Tokens',
    'usage.imageOutputTokens': 'Output Image Tokens',
    'usage.outputImageCount': 'Output Image Count',
    'usage.totalTokens': 'Total Tokens',
    'usage.thinkingTokens': 'Thinking Tokens',
    'usage.thinkingTokensShort': 'Think',
    'usage.contextUsagePercentage': 'Context Usage Percentage',
    'usage.contextWindow': 'Current Model Context',
    'usage.cacheTtlOverriddenHint': 'Cache TTL Override enabled',
    'usage.cacheTtlOverriddenLabel': 'TTL Override',
    'usage.cacheTtlOverridden5m': 'Billed as 5m',
    'usage.cacheTtlOverridden1h': 'Billed as 1h',
    'admin.usage.inputTokens': 'Input Tokens',
    'admin.usage.outputTokens': 'Output Tokens',
    'admin.usage.cacheReadTokens': 'Cache Read Tokens',
    'admin.usage.cacheCreationTokens': 'Cache Creation Tokens',
    'admin.usage.cacheCreation5mTokens': 'Cache Creation 5m Tokens',
    'admin.usage.cacheCreation1hTokens': 'Cache Creation 1h Tokens',
  }
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
    }),
  }
})

describe('UsageTokenCell', () => {
  it('defines real locale labels for output token breakdowns without replacing imageOutputTokens', () => {
    for (const [localeName, locale] of [['en', enLocale], ['zh', zhLocale]] as const) {
      const usage = (locale as { usage: Record<string, unknown> }).usage

      expect(usage.outputTextTokens, `${localeName}.usage.outputTextTokens`).toEqual(expect.any(String))
      expect(String(usage.outputTextTokens).trim(), `${localeName}.usage.outputTextTokens non-empty`).not.toBe('')
      expect(usage.imageOutputTokens, `${localeName}.usage.imageOutputTokens`).toEqual(expect.any(String))
      expect(String(usage.imageOutputTokens).trim(), `${localeName}.usage.imageOutputTokens non-empty`).not.toBe('')
    }
  })

  afterEach(() => {
    vi.restoreAllMocks()
    restoreWindowDescriptor('innerWidth', originalInnerWidthDescriptor)
  })

  it('vertically centers the token details icon within the token cell', () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: baseRow(),
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.get('[data-testid="usage-token-cell"]').classes()).toContain('items-center')
    expect(wrapper.get('[data-testid="usage-token-details-trigger"]').classes()).toContain('self-center')
    expect(wrapper.get('[data-testid="usage-token-details-trigger"]').classes()).not.toContain('mt-0.5')
  })

  it('renders image summary without route text in token cell and keeps cache row', async () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          input_tokens: 160,
          output_tokens: 1756,
          cache_creation_tokens: 0,
          cache_read_tokens: 32,
          cache_creation_5m_tokens: 0,
          cache_creation_1h_tokens: 0,
          cache_ttl_overridden: false,
          image_count: 1,
          image_size: '2K',
          billing_mode: 'image',
          upstream_endpoint: '/v1/responses',
          image_output_tokens: 1756,
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.text()).toContain('1张')
    expect(wrapper.text()).toContain('(2K)')
    expect(wrapper.text()).not.toContain('Responses')
    expect(wrapper.text()).not.toContain('Backend')
    expect(wrapper.text()).not.toContain('API')
    expect(wrapper.text()).toContain('160')
    expect(wrapper.text()).toContain('1,756')
    expect(wrapper.text()).not.toContain('Cache Read')
    expect(wrapper.text()).toContain('32')

    await wrapper.find('.group.relative').trigger('mouseenter')
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Token Breakdown')
    expect(text).toContain('Output Text Tokens')
    expect(text).toContain('0')
    expect(text).toContain('Output Image Tokens')
    expect(text).toContain('1,756')
    expect(text).toContain('Cache Breakdown')
  })

  it('renders input image and document/audio/video file counts in the cell and tooltip', async () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          ...baseRow(),
          image_count: 2,
          image_input_count: 10,
          // file_input_count aggregates non-image inputs such as documents, audio, and video.
          file_input_count: 3,
          image_size: '2K',
          billing_mode: 'image',
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    const inputFile = wrapper.get('[data-testid="usage-input-file-count"]')
    const inputImage = wrapper.get('[data-testid="usage-input-image-count"]')
    const outputImage = wrapper.get('[data-testid="usage-output-image-count"]')

    expect(inputFile.text()).toBe('3个')
    expect(inputImage.text()).toBe('10张')
    expect(outputImage.text()).toBe('2张(2K)')
    expect(inputFile.element.compareDocumentPosition(inputImage.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(inputImage.element.compareDocumentPosition(outputImage.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    await wrapper.get('[data-testid="usage-token-details-trigger"]').trigger('mouseenter')
    await nextTick()

    const findDetailRow = (label: string) =>
      wrapper.findAll('div').find((node) => {
        const children = node.element.children
        return children.length === 2 && children[0]?.textContent === label
      })

    expect(findDetailRow('输入文件数量')?.text()).toBe('输入文件数量3')
    expect(findDetailRow('输入图片数量')?.text()).toBe('输入图片数量10')
    expect(findDetailRow('Output Image Count')?.text()).toBe('Output Image Count2')
  })

  it('renders thinking tokens in the main cell and token details outside cache details', async () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          ...baseRow(),
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          thinking_tokens: 15,
          image_count: 0,
          image_size: null,
          billing_mode: 'token',
          image_output_tokens: 0,
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    const thinking = wrapper.get('[data-testid="usage-thinking-tokens"]')
    expect(thinking.text()).toContain('15')

    await wrapper.get('[data-testid="usage-token-details-trigger"]').trigger('mouseenter')
    await nextTick()

    const text = wrapper.text()
    const outputIndex = text.indexOf('Output Tokens')
    const thinkingIndex = text.indexOf('Thinking Tokens')
    const cacheIndex = text.indexOf('Cache Breakdown')
    expect(outputIndex).toBeGreaterThanOrEqual(0)
    expect(thinkingIndex).toBeGreaterThan(outputIndex)
    expect(text.slice(thinkingIndex, thinkingIndex + 40)).toContain('15')
    expect(cacheIndex === -1 || thinkingIndex < cacheIndex).toBe(true)
  })

  it('renders thinking and image output tokens in the same supplement row exactly once', () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          ...baseRow(),
          thinking_tokens: 15,
          cache_creation_tokens: 8,
          image_output_tokens: 1756,
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    const cacheLine = wrapper.get('[data-testid="usage-token-cache-line"]')
    const input = wrapper.get('[data-testid="usage-input-tokens"]')
    const output = wrapper.get('[data-testid="usage-output-tokens"]')
    const thinking = cacheLine.get('[data-testid="usage-thinking-tokens"]')
    const cacheRead = cacheLine.get('[data-testid="usage-cache-read-tokens"]')
    const cacheCreation = cacheLine.get('[data-testid="usage-cache-creation-tokens"]')
    const imageOutput = cacheLine.get('[data-testid="usage-image-output-tokens"]')

    expect(thinking.text()).toContain('15')
    expect(imageOutput.text()).toContain('1,756')
    expect(input.element.compareDocumentPosition(output.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(output.element.compareDocumentPosition(cacheRead.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(cacheRead.element.compareDocumentPosition(thinking.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(thinking.element.compareDocumentPosition(cacheCreation.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(cacheCreation.element.compareDocumentPosition(imageOutput.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(imageOutput.element).toBe(cacheLine.element.lastElementChild)
    expect(wrapper.findAll('[data-testid="usage-thinking-tokens"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="usage-image-output-tokens"]')).toHaveLength(1)
  })

  it('subtracts thinking tokens from fallback output text token breakdown', async () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          ...baseRow(),
          input_tokens: 10,
          output_tokens: 70,
          image_output_tokens: 20,
          thinking_tokens: 15,
          image_count: 0,
          image_size: null,
          billing_mode: 'token',
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.get('[data-testid="usage-token-details-trigger"]').trigger('mouseenter')
    await nextTick()

    const text = wrapper.text()
    expect(text).toContain('Output Text Tokens35')
    expect(text).toContain('Thinking Tokens15')
  })

  it.each([
    { edge: 'top', anchorTop: 20, expectedTop: 8 },
    { edge: 'bottom', anchorTop: window.innerHeight - 20, expectedTop: window.innerHeight - 8 - 200 },
  ])('flips token tooltip inside the mobile viewport near the right and $edge edges', async ({ anchorTop, expectedTop }) => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 320 })
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains('fixed')) return { left: 0, top: 0, right: 260, bottom: 200, width: 260, height: 200 } as DOMRect
      return { left: 300, top: anchorTop, right: 316, bottom: anchorTop + 16, width: 16, height: 16 } as DOMRect
    })

    const wrapper = mount(UsageTokenCell, {
      props: {
        row: baseRow(),
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.get('[data-testid="usage-token-details-trigger"]').trigger('mouseenter')
    await nextTick()
    await nextTick()

    const tooltip = wrapper.get('.fixed')
    const style = tooltip.attributes('style') ?? ''
    const left = Number(style.match(/left:\s*([\d.]+)px/)?.[1])
    const top = Number(style.match(/top:\s*([\d.]+)px/)?.[1])
    expect(left).toBe(300 - 8 - 260)
    expect(left + 260).toBeLessThanOrEqual(320 - 8)
    expect(top).toBe(expectedTop)
    expect(top).toBeGreaterThanOrEqual(8)
    expect(top + 200).toBeLessThanOrEqual(window.innerHeight - 8)
    expect(tooltip.classes()).not.toContain('-translate-x-full')
    expect(tooltip.classes()).not.toContain('-translate-y-1/2')
    wrapper.unmount()
  })

  it('shows Kiro context usage percentage and current model context in token details when present', async () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          ...baseRow(),
          input_tokens: 75_000,
          cache_read_tokens: 0,
          image_count: 0,
          image_size: null,
          billing_mode: 'token',
          image_output_tokens: 0,
          context_usage_percentage: 37.5,
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.find('.group.relative').trigger('mouseenter')
    await nextTick()

    expect(wrapper.text()).toContain('Context Usage Percentage')
    expect(wrapper.text()).toContain('37.5%')
    expect(wrapper.text()).toContain('Current Model Context')
    expect(wrapper.text()).toContain('200K')
  })

  it('formats current model context with M suffix when it reaches one million', async () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          ...baseRow(),
          input_tokens: 375_000,
          image_count: 0,
          image_size: null,
          billing_mode: 'token',
          image_output_tokens: 0,
          context_usage_percentage: 37.5,
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.find('.group.relative').trigger('mouseenter')
    await nextTick()

    expect(wrapper.text()).toContain('Current Model Context')
    expect(wrapper.text()).toContain('1M')
  })

  it('includes cached input when deriving current model context from context usage percentage', async () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          ...baseRow(),
          input_tokens: 25_000,
          cache_read_tokens: 50_000,
          cache_creation_tokens: 0,
          image_count: 0,
          image_size: null,
          billing_mode: 'token',
          image_output_tokens: 0,
          context_usage_percentage: 37.5,
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    await wrapper.find('.group.relative').trigger('mouseenter')
    await nextTick()

    expect(wrapper.text()).toContain('Current Model Context')
    expect(wrapper.text()).toContain('200K')
  })

  it('does not show route suffix for non-image rows', () => {
    const wrapper = mount(UsageTokenCell, {
      props: {
        row: {
          input_tokens: 12,
          output_tokens: 34,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_5m_tokens: 0,
          cache_creation_1h_tokens: 0,
          cache_ttl_overridden: false,
          image_count: 0,
          image_size: null,
          billing_mode: 'token',
          upstream_endpoint: '/v1/responses',
          image_output_tokens: 0,
        },
      },
      global: {
        stubs: {
          Icon: true,
          Teleport: true,
        },
      },
    })

    expect(wrapper.text()).not.toContain('Responses')
    expect(wrapper.text()).not.toContain('Backend')
    expect(wrapper.text()).not.toContain('API')
    expect(wrapper.text()).toContain('12')
    expect(wrapper.text()).toContain('34')
  })
})
