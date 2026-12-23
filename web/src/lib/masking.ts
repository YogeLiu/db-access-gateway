export const maskModes: Record<string, string> = {
  plain: '明文',
  partial: '半脱敏',
  name: '姓名（按字数）',
  content: '内容脱敏（JSON / 长文本）',
  full: '全脱敏',
}

export const maskFormats: { id: string; label: string; prefix: number; suffix: number }[] = [
  { id: 'phone', label: '手机号：前 3 后 4', prefix: 3, suffix: 4 },
  { id: 'name', label: '首尾：前 1 后 1', prefix: 1, suffix: 1 },
  { id: 'id', label: '身份证：前 4 后 4', prefix: 4, suffix: 4 },
]

export function maskFormatOf(prefix: number, suffix: number) {
  return maskFormats.find((format) => format.prefix === prefix && format.suffix === suffix)?.id ?? 'custom'
}

// Mirrors masking.Apply on the server, which decides the real result.
export function previewMask(sample: string, mode: string, prefix: number, suffix: number) {
  const chars = Array.from(sample)
  if (mode === 'plain') return sample
  if (mode === 'name' && chars.length === 2) return '*' + chars[1]
  if (mode === 'name' && chars.length > 2) return chars[0] + '*' + chars[chars.length - 1]
  if (mode === 'partial' && chars.length > prefix + suffix) {
    return chars.slice(0, prefix).join('') + '****' + chars.slice(chars.length - suffix).join('')
  }
  return '******'
}
