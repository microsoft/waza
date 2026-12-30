// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import {
	llmsCorpusIntegration,
	resolveSiteSettings,
} from './scripts/llms-links.mjs';

const settings = resolveSiteSettings();

// https://astro.build/config
export default defineConfig({
	site: settings.site,
	base: settings.base,
	// Preserve the site's existing CSS specificity while upgrading Starlight.
	scopedStyleStrategy: 'where',
	integrations: [
		starlight({
			title: 'waza',
			description: 'Evaluate agent workflows, skills, and custom agents',
			components: {
				Header: './src/components/Header.astro',
			},
			expressiveCode: {
				themes: ['github-light', 'github-dark'],
			},
			social: [
				{ icon: 'github', label: 'GitHub', href: 'https://github.com/microsoft/waza' }
			],
			customCss: ['./src/styles/custom.css'],
			sidebar: [
				{
					label: 'Overview',
					slug: 'overview',
				},
				{
					label: 'Concepts and Learning Path',
					slug: 'concepts',
				},
				{
					label: 'Quick Start',
					slug: 'quick-start',
				},
				{
					label: 'Getting Started',
					slug: 'getting-started',
				},
				{
					label: 'Production Integration',
					items: [
						{ label: 'Assurance Package', slug: 'guides/production-integration-assurance' },
						{ label: 'Execution Provenance', slug: 'guides/execution-provenance' },
						{ label: 'Component Inventories', slug: 'guides/component-inventory' },
						{ label: 'Execution Telemetry', slug: 'guides/execution-telemetry' },
						{ label: 'Execution Budgets', slug: 'guides/execution-budgets' },
						{ label: 'Execution Isolation', slug: 'guides/execution-isolation' },
						{ label: 'External Execution Adapters', slug: 'guides/runner-adapters' },
					],
				},
				{
					label: 'Guides',
					items: [
						{ label: 'Writing Eval Specs', slug: 'guides/eval-yaml' },
						{ label: 'AI Agents and Documentation', slug: 'guides/docs-assistant' },
						{ label: 'Offline Eval Preflight', slug: 'guides/preflight' },
						{ label: 'Dependency Recovery', slug: 'guides/dependency-recovery' },

						{ label: 'Controlled comparisons', slug: 'guides/controlled-comparisons' },
						{ label: 'Preserving Existing Workflows', slug: 'guides/compatibility' },
						{ label: 'External Assertion Interoperability', slug: 'guides/external-interoperability' },
						{ label: 'Harbor Integration', slug: 'guides/harbor' },
						{ label: 'Optimizer Adapters', slug: 'guides/optimizer-adapters' },
						{ label: 'Runner Contract & API', slug: 'guides/runner-contract' },
						{ label: 'Runner Logical Identities', slug: 'guides/runner-identities' },
						{ label: 'Runner Terminal Outcomes', slug: 'guides/runner-terminal' },
						{ label: 'Execution Budgets', slug: 'guides/execution-budgets' },
						{ label: 'Durable Execution Operations', slug: 'guides/durable-execution' },
						{ label: 'Immutable Artifacts', slug: 'guides/immutable-artifacts' },
						{ label: 'Execution Provenance', slug: 'guides/execution-provenance' },
						{ label: 'Execution Isolation', slug: 'guides/execution-isolation' },
						{ label: 'Component Inventories', slug: 'guides/component-inventory' },
						{ label: 'Aggregate Completed Manifests', slug: 'guides/manifest-aggregation' },
						{ label: 'Reviewing Evidence States', slug: 'guides/evidence-review' },
						{ label: 'Local Runner Compatibility', slug: 'guides/runner-compatibility' },
						{ label: 'Local Runner Container', slug: 'guides/runner-container' },
						{ label: 'External Execution Adapters', slug: 'guides/runner-adapters' },
						{ label: 'Evaluating Custom Agents', slug: 'guides/custom-agents' },
						{ label: 'Validators & Graders', slug: 'guides/graders' },
						{ label: 'Spec Verification', slug: 'guides/spec-verify' },
						{ label: 'Token Limits', slug: 'guides/token-limits' },
						{ label: 'Web Dashboard', slug: 'guides/dashboard' },
						{ label: 'Dashboard Lab (Prototype)', slug: 'guides/dashboard-lab' },
						{ label: 'Explore the Dashboard', slug: 'guides/dashboard-explore' },
						{ label: 'CI/CD Integration', slug: 'guides/ci-cd' },
						{ label: 'OpenTelemetry Tracing', slug: 'guides/otel' },
						{ label: 'Product Usage Telemetry', slug: 'guides/usage-telemetry' },
						{ label: 'Execution Telemetry Correlation', slug: 'guides/execution-telemetry' },
						{ label: 'Adversarial Harness', slug: 'guides/adversarial' },
						{ label: 'Snapshot & Replay', slug: 'guides/snapshot-replay' },
						{ label: 'Azure Storage', slug: 'guides/azure-storage' },
					],
				},
				{
					label: 'Reference',
					items: [
						{ label: 'CLI Commands', slug: 'reference/cli' },
						{ label: 'Project Configuration', slug: 'reference/waza-yaml' },
						{ label: 'Statistical Fields', slug: 'reference/statistical-fields' },
						{ label: 'YAML Schema', slug: 'reference/schema' },
						{ label: 'Rubric Library', slug: 'reference/rubrics' },
						{ label: 'Schema Changes', slug: 'reference/schema-changes' },
						{ label: 'Troubleshooting Errors', slug: 'reference/errors' },
						{
							label: 'Releases',
							items: [
								{ label: 'Overview & downloads', slug: 'reference/releases' },
								{ label: 'Waza v0.43.0', slug: 'releases/v0-43-0' },
								{ label: 'Waza v0.42.9', slug: 'releases/v0-42-9' },
								{ label: 'Waza v0.42.8', slug: 'releases/v0-42-8' },
								{ label: 'Waza v0.42.7', slug: 'releases/v0-42-7' },
								{ label: 'Waza v0.42.6', slug: 'releases/v0-42-6' },
								{ label: 'Waza v0.42.5', slug: 'releases/v0-42-5' },
								{ label: 'Waza v0.42.4', slug: 'releases/v0-42-4' },
								{ label: 'Waza v0.42.3', slug: 'releases/v0-42-3' },
								{ label: 'Waza v0.42.2', slug: 'releases/v0-42-2' },
								{ label: 'Waza v0.42.1', slug: 'releases/v0-42-1' },
								{ label: 'Waza v0.42.0', slug: 'releases/v0-42-0' },
								{ label: 'Waza v0.41.0', slug: 'releases/v0-41-0' },
								{ label: 'Waza v0.40.1', slug: 'releases/v0-40-1' },
								{ label: 'Waza v0.40.0', slug: 'releases/v0-40-0' },
								{ label: 'Waza v0.39.0', slug: 'releases/v0-39-0' },
								{ label: 'Introducing Dashboard Lab', slug: 'releases/dashboard-lab' },
							],
						},
					],
				},
				{
					label: 'About',
					slug: 'about',
				},
			],
		}),
		llmsCorpusIntegration(),
	],
});
