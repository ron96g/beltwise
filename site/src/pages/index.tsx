import type {ReactNode} from 'react';
import Layout from '@theme/Layout';
import Link from '@docusaurus/Link';
import useBaseUrl from '@docusaurus/useBaseUrl';

const features = [
  {
    title: 'Compose your factory',
    text: 'Combine agents, skills, typed artifacts, checks, gates, and publication effects into workflows that match how your team works.',
  },
  {
    title: 'Start where work starts',
    text: 'Import GitHub or GitLab issues and change requests, or create an item manually. Each trigger feeds the same configurable workflow engine.',
  },
  {
    title: 'Keep people in control',
    text: 'Inspect evidence, answer questions, give anchored feedback, and approve important decisions before anything is published.',
  },
];

export default function Home(): ReactNode {
  return (
    <Layout
      title="The Factory Must Grow"
      description="Composable AI-driven workflows for software delivery, with humans at the controls.">
      <main>
        <section className="homeHero" aria-labelledby="home-title">
          <img className="homeLogo" src={useBaseUrl('img/icon.png')} alt="" width="160" height="160" />
          <p className="homeEyebrow">AI-DLC as code</p>
          <h1 id="home-title">BELTWISE</h1>
          <p className="homeTagline">The Factory Must Grow</p>
          <p className="homeLead">
            Turn intent into plans, code, verification evidence, and reviewed changes with composable agent workflows.
          </p>
          <div className="homeActions">
            <Link className="button button--primary button--lg" to="/guide/getting-started/">
              Install BELTWISE
            </Link>
            <Link className="button button--secondary button--lg" to="/guide/agent-guide/">
              Task your agent
            </Link>
          </div>
        </section>

        <section className="homeSection" aria-labelledby="why-title">
          <h2 id="why-title">One factory. Your building blocks.</h2>
          <ul className="featureGrid">
            {features.map((feature) => (
              <li key={feature.title} className="featureCard">
                <h3>{feature.title}</h3>
                <p>{feature.text}</p>
              </li>
            ))}
          </ul>
        </section>

        <section className="homeSection" aria-labelledby="planes-title">
          <h2 id="planes-title">A clear boundary between decisions and execution.</h2>
          <ul className="featureGrid">
            <li className="featureCard">
              <h3>Control plane: decide and record</h3>
              <p>
                A Kubernetes-native operator reconciles everything-as-code definitions into workflows, checks,
                artifacts, approvals, and publications. It evaluates evidence and keeps the authoritative record.
              </p>
            </li>
            <li className="featureCard">
              <h3>Data plane: execute and report</h3>
              <p>
                OpenCode hosts each agent in an enforced sandbox. Run-scoped tokens, restricted egress, gVisor on
                Kubernetes, scoped MCP tools, and untrusted exports keep execution away from control-plane authority.
              </p>
            </li>
          </ul>
          <p>
            <Link to="/guide/architecture/">Explore the operator, OpenCode harness, and security model →</Link>
          </p>
        </section>

        <section className="agentCallout" aria-labelledby="agent-title">
          <div>
            <p className="homeEyebrow">Built for agent handoff</p>
            <h2 id="agent-title">One link. The whole user manual.</h2>
            <p>
              Give your agent the plain-text guide and a task. It can learn how to install BELTWISE, configure building
              blocks, define artifacts, and create workflows without reading internal design documents.
            </p>
          </div>
          <code className="agentLink">https://ron96g.github.io/beltwise/llms-full.txt</code>
        </section>
      </main>
    </Layout>
  );
}
