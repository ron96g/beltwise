import type {Config} from '@docusaurus/types';
import type * as Preset from '@docusaurus/preset-classic';

const config: Config = {
  title: 'BELTWISE',
  tagline: 'The Factory Must Grow',
  favicon: 'img/icon.png',
  url: 'https://ron96g.github.io',
  baseUrl: '/beltwise/',
  organizationName: 'ron96g',
  projectName: 'beltwise',
  trailingSlash: false,
  onBrokenLinks: 'throw',
  markdown: {
    mermaid: true,
    hooks: {
      onBrokenMarkdownLinks: 'throw',
    },
  },
  i18n: {
    defaultLocale: 'en',
    locales: ['en'],
  },
  presets: [
    [
      'classic',
      {
        docs: {
          path: '../docs/guide',
          routeBasePath: 'guide',
          sidebarPath: './sidebars.ts',
          editUrl: 'https://github.com/ron96g/beltwise/edit/main/docs/guide/',
        },
        blog: false,
        pages: {},
        theme: {
          customCss: './src/css/custom.css',
        },
      } satisfies Preset.Options,
    ],
  ],
  themes: [
    '@docusaurus/theme-mermaid',
    [
      '@easyops-cn/docusaurus-search-local',
      {
        hashed: true,
        language: ['en'],
        indexDocs: true,
        indexPages: true,
        indexBlog: false,
        docsDir: '../docs/guide',
        docsRouteBasePath: '/guide',
        searchResultLimits: 8,
        highlightSearchTermsOnTargetPage: true,
      },
    ],
  ],
  themeConfig: {
    image: 'img/icon.png',
    mermaid: {
      theme: {light: 'base', dark: 'base'},
      options: {
        themeVariables: {
          fontFamily: 'system-ui, sans-serif',
          fontSize: '18px',
          lineColor: '#0f766e',
          textColor: '#0f172a',
          edgeLabelBackground: '#f8fafc',
          tertiaryColor: '#f8fafc',
        },
      },
    },
    colorMode: {
      defaultMode: 'dark',
      respectPrefersColorScheme: true,
    },
    navbar: {
      title: 'BELTWISE',
      logo: {
        alt: '',
        src: 'img/icon.png',
      },
      items: [
        {to: '/guide/getting-started/', label: 'Get started', position: 'left'},
        {to: '/guide/building-blocks/', label: 'Configure', position: 'left'},
        {to: '/guide/architecture/', label: 'How it works', position: 'left'},
        {to: '/guide/agent-guide/', label: 'For your agent', position: 'left'},
        {
          href: 'https://github.com/ron96g/beltwise',
          label: 'GitHub',
          position: 'right',
        },
      ],
    },
    footer: {
      style: 'dark',
      links: [
        {
          title: 'Learn',
          items: [
            {label: 'Getting started', to: '/guide/getting-started/'},
            {label: 'Building blocks', to: '/guide/building-blocks/'},
            {label: 'Workflows', to: '/guide/workflows/'},
          ],
        },
        {
          title: 'Agent resources',
          items: [
            {label: 'Agent handoff', to: '/guide/agent-guide/'},
            {label: 'llms.txt', href: 'https://ron96g.github.io/beltwise/llms.txt'},
            {label: 'Full guide', href: 'https://ron96g.github.io/beltwise/llms-full.txt'},
          ],
        },
        {
          title: 'Project',
          items: [
            {label: 'GitHub', href: 'https://github.com/ron96g/beltwise'},
            {label: 'Contributing', href: 'https://github.com/ron96g/beltwise/blob/main/CONTRIBUTING.md'},
            {label: 'Apache-2.0', href: 'https://github.com/ron96g/beltwise/blob/main/LICENSE'},
          ],
        },
      ],
      copyright: 'Copyright © 2026 BELTWISE contributors. Apache-2.0.',
    },
  },
};

export default config;
