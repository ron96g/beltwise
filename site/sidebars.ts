import type {SidebarsConfig} from '@docusaurus/plugin-content-docs';

const sidebars: SidebarsConfig = {
  guide: [
    {
      type: 'category',
      label: 'Start here',
      link: {type: 'doc', id: 'README'},
      items: ['getting-started', 'agent-guide', 'concepts', 'architecture'],
    },
    {
      type: 'category',
      label: 'Configure your factory',
      items: ['building-blocks', 'artifacts', 'workflows', 'stage-blocks'],
    },
    {
      type: 'category',
      label: 'Use BELTWISE',
      items: [
        'user-journey',
        'gates',
        'how-to/create-a-work-item',
        'how-to/sync-from-a-source',
        'how-to/review-and-approve-a-gate',
        'how-to/answer-a-clarification',
        'how-to/restart-an-item',
        'how-to/troubleshoot',
      ],
    },
  ],
};

export default sidebars;
