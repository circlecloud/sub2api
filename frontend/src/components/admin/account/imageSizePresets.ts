export const imageSizeRatios = ['1:1', '2:3', '3:2', '3:4', '4:3', '4:5', '5:4', '9:16', '16:9', '21:9'] as const
export type ImageSizeRatio = typeof imageSizeRatios[number] | 'auto'
export type ImageSizeTier = 'auto' | '1K' | '2K' | '4K'

// Explicit pixel presets: tier names are not fixed edge lengths.
export const imageSizePresets: Record<Exclude<ImageSizeTier, 'auto'>, readonly string[]> = {
  '1K': ['1280x1280', '848x1280', '1280x848', '960x1280', '1280x960', '1024x1280', '1280x1024', '720x1280', '1280x720', '1280x544'],
  '2K': ['2048x2048', '1360x2048', '2048x1360', '1536x2048', '2048x1536', '1632x2048', '2048x1632', '1152x2048', '2048x1152', '2048x864'],
  '4K': ['2880x2880', '2336x3520', '3520x2336', '2480x3312', '3312x2480', '2560x3216', '3216x2560', '2160x3840', '3840x2160', '3840x1632']
}

export function resolveImageSize(tier: ImageSizeTier, ratio: ImageSizeRatio): string {
  if (tier === 'auto') return 'auto'
  return ratio === 'auto' ? tier.toLowerCase() : imageSizePresets[tier][imageSizeRatios.indexOf(ratio)]!
}
