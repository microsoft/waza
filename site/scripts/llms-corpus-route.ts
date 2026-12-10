import type { APIRoute } from 'astro';
import mdxServer from '@astrojs/mdx/server.js';
import { experimental_AstroContainer } from 'astro/container';
import { getCollection, render } from 'astro:content';
import rehypeParse from 'rehype-parse';
import rehypeRemark from 'rehype-remark';
import remarkGfm from 'remark-gfm';
import remarkStringify from 'remark-stringify';
import { unified } from 'unified';
import {
	documentationBaseUrl,
	normalizeCorpusMarkdown,
	pageUrlForEntry,
	resolveSiteSettings,
} from './llms-links.mjs';

const settings = resolveSiteSettings();
const projectName = 'Waza';
const description =
	'Evaluate agent workflows, skills, and custom agents with reproducible evidence.';
const promotedPrefixes = ['index', 'overview', 'quick-start', 'getting-started'];
const astroContainer = await experimental_AstroContainer.create({
	renderers: [{ name: 'astro:jsx', ssr: mdxServer }],
});
const htmlToMarkdown = unified()
	.use(rehypeParse, { fragment: true })
	.use(normalizeRenderedHtml)
	.use(rehypeRemark)
	.use(remarkGfm)
	.use(remarkStringify);

export const prerender = true;

export const GET: APIRoute = async (context) => {
	const path = context.url.pathname;
	if (path.endsWith('/llms.txt')) return new Response(generateIndex());

	const body = await generateCorpus(context);
	return new Response(body);
};

function generateIndex() {
	const docsBase = documentationBaseUrl(settings);
	const fullUrl = new URL('llms-full.txt', docsBase).href;
	return [
		`# ${projectName}`,
		`> ${description}`,
		'## Documentation Sets',
		`- [Complete documentation](${fullUrl}): the full documentation for ${projectName}`,
		'## Notes',
		`- The complete documentation includes all content from the official documentation
- The content is automatically generated from the same source as the official documentation`,
		'',
	].join('\n\n');
}

async function generateCorpus(context: Parameters<APIRoute>[0]) {
	const entries = (await getCollection('docs', (entry) => !entry.data.draft)).sort(compareEntries);
	const segments = [
		`<SYSTEM>This is the full developer documentation for ${projectName}</SYSTEM>`,
	];

	for (const entry of entries) {
		const entrySegments = [`# ${entry.data.hero?.title || entry.data.title}`];
		const entryDescription = entry.data.hero?.tagline || entry.data.description;
		if (entryDescription) entrySegments.push(`> ${entryDescription}`);

		const pageUrl = pageUrlForEntry(entry, settings);
		const markdown = await entryToMarkdown(entry, context);
		entrySegments.push(await normalizeCorpusMarkdown(markdown, pageUrl, settings));
		segments.push(entrySegments.join('\n\n'));
	}

	return segments.join('\n\n');
}

async function entryToMarkdown(
	entry: Awaited<ReturnType<typeof getCollection>>[number],
	context: Parameters<APIRoute>[0],
) {
	const { Content } = await render(entry);
	const html = await astroContainer.renderToString(Content, context);
	return String(await htmlToMarkdown.process(html)).trim();
}

function normalizeRenderedHtml() {
	return (tree: HtmlNode) => {
		transformChildren(tree, (node) => {
			if (hasClass(node, 'expressive-code')) {
				const pre = findNode(node, (candidate) => candidate.tagName === 'pre');
				const code = findNode(pre, (candidate) => candidate.tagName === 'code');
				const caption = findNode(node, (candidate) => candidate.tagName === 'figcaption');
				const language = propertyText(pre?.properties?.dataLanguage);
				const captionText = caption ? textContent(caption).trim() : '';
				const lines = code
					? findNodes(code, (candidate) => hasClass(candidate, 'ec-line')).map(textContent)
					: [];
				const preNode: HtmlNode = {
					type: 'element',
					tagName: 'pre',
					properties: language ? { dataLanguage: language } : {},
					children: [{
						type: 'element',
						tagName: 'code',
						properties: language ? { className: [`language-${language}`] } : {},
						children: [{ type: 'text', value: lines.join('\n') }],
					}],
				};
				if (!captionText) return preNode;
				return {
					type: 'element',
					tagName: 'div',
					properties: {},
					children: [
						{
							type: 'element',
							tagName: 'p',
							properties: {},
							children: [{
								type: 'element',
								tagName: 'strong',
								properties: {},
								children: [{ type: 'text', value: captionText }],
							}],
						},
						preNode,
					],
				};
			}
			if (node.tagName === 'script' || node.tagName === 'style' || hasClass(node, 'sr-only')) {
				return null;
			}
			return node;
		});
	};
}

function transformChildren(
	node: HtmlNode,
	transform: (node: HtmlNode) => HtmlNode | null,
) {
	if (!node.children) return;
	const children: HtmlNode[] = [];
	for (const child of node.children) {
		const transformed = child.type === 'element' ? transform(child) : child;
		if (!transformed) continue;
		transformChildren(transformed, transform);
		children.push(transformed);
	}
	node.children = children;
}

function findNode(
	node: HtmlNode | undefined,
	predicate: (candidate: HtmlNode) => boolean,
): HtmlNode | undefined {
	if (!node) return undefined;
	if (predicate(node)) return node;
	for (const child of node.children ?? []) {
		const found = findNode(child, predicate);
		if (found) return found;
	}
	return undefined;
}

function findNodes(node: HtmlNode, predicate: (candidate: HtmlNode) => boolean) {
	const matches: HtmlNode[] = [];
	const visit = (candidate: HtmlNode) => {
		if (predicate(candidate)) matches.push(candidate);
		for (const child of candidate.children ?? []) visit(child);
	};
	visit(node);
	return matches;
}

function textContent(node: HtmlNode): string {
	if (node.type === 'text') return node.value ?? '';
	return (node.children ?? []).map(textContent).join('');
}

function hasClass(node: HtmlNode, className: string) {
	const classes = node.properties?.className;
	return Array.isArray(classes) ? classes.includes(className) : classes === className;
}

function propertyText(value: unknown) {
	return typeof value === 'string' || typeof value === 'number' ? String(value) : undefined;
}

type HtmlNode = {
	type: string;
	tagName?: string;
	value?: string;
	properties?: Record<string, unknown>;
	children?: HtmlNode[];
};

function compareEntries(left: Awaited<ReturnType<typeof getCollection>>[number], right: Awaited<ReturnType<typeof getCollection>>[number]) {
	const priority = (id: string) => {
		const index = promotedPrefixes.findIndex((prefix) => id === prefix || id.startsWith(`${prefix}/`) || id.startsWith(prefix));
		return index < 0 ? promotedPrefixes.length : index;
	};
	return priority(left.id) - priority(right.id) || left.id.localeCompare(right.id, 'en');
}
