import remarkParse from 'remark-parse';
import remarkStringify from 'remark-stringify';
import { unified } from 'unified';
import { visit } from 'unist-util-visit';
import remarkGfm from 'remark-gfm';

const DEFAULT_SITE = 'https://microsoft.github.io/waza';
const DEFAULT_BASE = '/waza';
const AUTHORING_BASE = normalizeBase(new URL(DEFAULT_SITE).pathname);

export function resolveSiteSettings(env = process.env) {
	return {
		site: env.ASTRO_SITE || DEFAULT_SITE,
		base: normalizeBase(env.ASTRO_BASE ?? DEFAULT_BASE),
	};
}

export function normalizeBase(raw) {
	if (!raw || raw === '/') return '/';
	const normalized = raw.startsWith('/') ? raw : `/${raw}`;
	return normalized.replace(/\/+$/, '') || '/';
}

export function documentationBaseUrl({ site, base }) {
	return new URL(ensureTrailingSlash(base), site);
}

export function resolveDocumentationHref(href, pageUrl, settings) {
	const url = href.trim();
	if (!url || /^[a-z][a-z\d+.-]*:/i.test(url) || url.startsWith('//')) return href;

	const docsBase = documentationBaseUrl(settings);
	if (!url.startsWith('/')) return new URL(url, pageUrl).href;

	const configuredSitePath = normalizeBase(new URL(settings.site).pathname);
	const effectiveBasePath = settings.base;
	const knownBase = [effectiveBasePath, configuredSitePath, AUTHORING_BASE].find(
		(prefix) => prefix !== '/' && (url === prefix || url.startsWith(`${prefix}/`)),
	);
	const relativeUrl = knownBase ? url.slice(knownBase.length).replace(/^\//, '') : url.replace(/^\//, '');
	return new URL(relativeUrl, docsBase).href;
}

export async function normalizeCorpusMarkdown(markdown, pageUrl, settings) {
	const file = await unified()
		.use(remarkParse)
		.use(remarkGfm)
		.use(() => (tree) => {
			visit(tree, (node) => {
				if (
					(node.type === 'link' || node.type === 'image' || node.type === 'definition') &&
					typeof node.url === 'string'
				) {
					node.url = resolveDocumentationHref(node.url, pageUrl, settings);
				}
			});
		})
		.use(remarkStringify)
		.process(markdown);
	return String(file).trim();
}

export function pageUrlForEntry(entry, settings) {
	const sourceId = entry.id.replace(/\.(?:md|mdx)$/i, '');
	const configuredSlug = typeof entry.data?.slug === 'string'
		? entry.data.slug
		: sourceId.replace(/\/index$/i, '');
	const slug = configuredSlug === 'index' ? '' : configuredSlug.replace(/^\/+/, '');
	return new URL(slug ? ensureTrailingSlash(slug) : '', documentationBaseUrl(settings));
}

export function llmsCorpusIntegration() {
	return {
		name: 'waza-llms-corpus',
		hooks: {
			// The Starlight llms plugin exposes no public per-entry transform hook.
			// These two public Astro routes avoid depending on package internals.
			'astro:config:setup': ({ injectRoute }) => {
				const entrypoint = new URL('./llms-corpus-route.ts', import.meta.url);
				injectRoute({ entrypoint, pattern: '/llms.txt', prerender: true });
				injectRoute({ entrypoint, pattern: '/llms-full.txt', prerender: true });
			},
		},
	};
}

function ensureTrailingSlash(value) {
	return value.endsWith('/') ? value : `${value}/`;
}
