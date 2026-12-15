import { describe, expect, it } from 'vitest'
import {
  codepoints,
  contentError,
  normalizeUsername,
  passwordBytes,
  safeNext,
  unique,
} from './utils'
import { ApiError, unknownResult } from '../api/http'
describe('输入与跳转', () => {
  it('区分 Unicode 码点与 UTF-8 字节', () => {
    expect(codepoints('好😀')).toBe(2)
    expect(passwordBytes('好😀')).toBe(7)
  })
  it('只标准化用户名', () => {
    expect(normalizeUsername(' Alice_01 ')).toBe('alice_01')
  })
  it.each(['', '  ', '\0hello', '😀'.repeat(1001)])(
    '拒绝无效评论 %j',
    (value) => {
      expect(contentError(value, 1000)).not.toBe('')
    },
  )
  it('接受边界长度', () => {
    expect(contentError('😀'.repeat(1000), 1000)).toBe('')
  })
  it.each([
    'https://evil.example',
    '//evil.example',
    '/\\evil',
    '/%2fexample',
    '/%5cexample',
    '/login?next=/hot',
    '/register',
    '/hot\n',
    '/%00',
    '/%zz',
  ])('拒绝不安全 next %j', (value) => {
    expect(safeNext(value)).toBe('/feed')
  })
  it('保留站内查询和定位', () => {
    expect(safeNext('/posts/123?compose=1#comment-456')).toBe(
      '/posts/123?compose=1#comment-456',
    )
  })
  it('保留大整数 ID 并去重', () => {
    expect(
      unique([{ id: '2131807509009141760' }, { id: '2131807509009141760' }]),
    ).toHaveLength(1)
  })
})
describe('非幂等写入错误', () => {
  it.each([0, 500, 502, 503, 504])('%i 属于结果未知', (status) =>
    expect(unknownResult(new ApiError(status))).toBe(true),
  )
  it.each([400, 401, 403, 404, 409, 413, 429])('%i 属于明确拒绝', (status) =>
    expect(unknownResult(new ApiError(status))).toBe(false),
  )
})
