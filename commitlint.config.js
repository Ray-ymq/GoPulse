/** @type {import('@commitlint/types').UserConfig} */
module.exports = {
  extends: ['@commitlint/config-conventional'],
  rules: {
    // 允许的 type，与 COMMIT_CONVENTION.md 第 3 节保持一致
    'type-enum': [
      2,
      'always',
      ['feat', 'fix', 'docs', 'style', 'refactor', 'perf', 'test', 'build', 'ci', 'chore', 'revert'],
    ],
    'type-case': [2, 'always', 'lower-case'],
    'type-empty': [2, 'never'],

    // scope 可省略；存在时必须为小写 kebab-case
    'scope-enum': [
      1, // 提示级：新增 scope 不应阻塞提交，仅提醒
      'always',
      [
        'api',
        'handler',
        'service',
        'model',
        'store',
        'db',
        'config',
        'middleware',
        'cmd',
        'deps',
        'ci',
        'docs',
      ],
    ],
    'scope-case': [2, 'always', 'kebab-case'],

    // subject：中文与专有名词不宜受 case 约束
    'subject-case': [0],
    'subject-empty': [2, 'never'],
    'subject-full-stop': [2, 'never', '.'],

    // 标题行长度
    'header-max-length': [2, 'always', 72],
    'header-min-length': [2, 'always', 8],

    // 结构
    'body-leading-blank': [2, 'always'],
    'footer-leading-blank': [2, 'always'],
    'body-max-line-length': [1, 'always', 100],
  },
};
