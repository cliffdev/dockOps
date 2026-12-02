import js from '@eslint/js'
import pluginVue from 'eslint-plugin-vue'
import vueTsEslintConfig from '@vue/eslint-config-typescript'
import prettier from 'eslint-config-prettier'

// 前端 lint 门禁（L2）。只保留能真正拦住 bug 的规则；格式交给 Prettier，
// 避免 lint 与 formatter 互相打架。
export default [
  { ignores: ['dist/**', 'node_modules/**', 'coverage/**'] },
  js.configs.recommended,
  ...pluginVue.configs['flat/essential'],
  ...vueTsEslintConfig(),
  prettier,
  {
    files: ['**/*.{ts,vue,js}'],
    languageOptions: {
      globals: {
        __APP_VERSION__: 'readonly',
      },
    },
    rules: {
      // 组件名在原型里是单词形式（LineChart 等已有前缀），模板里另有约定
      'vue/multi-word-component-names': 'off',
      // TS 里同名未使用参数用下划线占位是项目约定
      'no-unused-vars': 'off',
      '@typescript-eslint/no-unused-vars': ['warn', { argsIgnorePattern: '^_', varsIgnorePattern: '^_' }],
      // 后端返回的行数据是动态 JSON（列随 Docker 版本变化），显式 any 是
      // 既有约定；改成 unknown 需要重写所有解析点，不在卫生项范围内。
      '@typescript-eslint/no-explicit-any': 'off',
    },
  },
]
