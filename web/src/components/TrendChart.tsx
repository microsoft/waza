import { useState, useRef, useEffect, useId, useMemo } from "react";

export interface DataPoint {
  label: string;
  value: number;
}

interface YAxisBounds {
  minDomain?: number;
  maxDomain?: number;
}

interface TrendChartProps extends YAxisBounds {
  title: string;
  data: DataPoint[];
  formatValue: (v: number) => string;
}

const PADDING = { top: 20, right: 16, bottom: 32, left: 56 };
const CHART_HEIGHT = 200;
const GRID_LINES = 5;
const MAX_PAD_EXPANSIONS = 20;

function clampMin(yMin: number, minVal: number, minDomain?: number): number {
  return minDomain !== undefined
    ? Math.min(minVal, Math.max(minDomain, yMin))
    : yMin;
}

function clampMax(yMax: number, maxVal: number, maxDomain?: number): number {
  return maxDomain !== undefined
    ? Math.max(maxVal, Math.min(maxDomain, yMax))
    : yMax;
}

function buildGridYValues(
  yMin: number,
  yMax: number,
  gridLines: number,
): number[] {
  if (gridLines <= 1) return [yMin];
  const yRange = yMax - yMin || 1;
  return Array.from(
    { length: gridLines },
    (_, index) => yMin + (yRange * index) / (gridLines - 1),
  );
}

function hasDistinctLabels(
  values: readonly number[],
  formatValue: (v: number) => string,
): boolean {
  const seen = new Set<string>();
  for (const value of values) {
    const label = formatValue(value);
    if (seen.has(label)) return false;
    seen.add(label);
  }
  return true;
}

function deduplicateByLabel(
  values: readonly number[],
  formatValue: (v: number) => string,
): number[] {
  const seen = new Set<string>();
  return values.filter((value) => {
    const label = formatValue(value);
    if (seen.has(label)) return false;
    seen.add(label);
    return true;
  });
}

function computeYAxisDomain(
  values: readonly number[],
  gridLines: number,
  bounds: YAxisBounds = {},
  formatValue?: (v: number) => string,
) {
  let minVal = Infinity;
  let maxVal = -Infinity;
  for (const value of values) {
    minVal = Math.min(minVal, value);
    maxVal = Math.max(maxVal, value);
  }
  if (!Number.isFinite(minVal) || !Number.isFinite(maxVal)) {
    const yMin = bounds.minDomain ?? 0;
    const yMax = bounds.maxDomain ?? yMin + 1;
    const yRange = yMax - yMin || 1;
    return {
      yMin,
      yMax,
      yRange,
      gridYValues: buildGridYValues(yMin, yMax, gridLines),
    };
  }

  const { minDomain, maxDomain } = bounds;
  const pad =
    maxVal !== minVal
      ? (maxVal - minVal) * 0.1
      : minDomain !== undefined && maxDomain !== undefined
        ? (maxDomain - minDomain) * 0.1
        : Math.abs(minVal) * 0.1 || 1;

  let yMin = clampMin(minVal - pad, minVal, minDomain);
  let yMax = clampMax(maxVal + pad, maxVal, maxDomain);
  let gridYValues = buildGridYValues(yMin, yMax, gridLines);

  if (
    formatValue &&
    maxVal === minVal &&
    !hasDistinctLabels(gridYValues, formatValue)
  ) {
    let expandedPad = pad;
    for (let attempt = 0; attempt < MAX_PAD_EXPANSIONS; attempt++) {
      expandedPad *= 2;
      const nextMin = clampMin(minVal - expandedPad, minVal, minDomain);
      const nextMax = clampMax(maxVal + expandedPad, maxVal, maxDomain);
      if (nextMin === yMin && nextMax === yMax) break;
      yMin = nextMin;
      yMax = nextMax;
      gridYValues = buildGridYValues(yMin, yMax, gridLines);
      if (hasDistinctLabels(gridYValues, formatValue)) break;
    }
  }

  if (formatValue && !hasDistinctLabels(gridYValues, formatValue)) {
    gridYValues = deduplicateByLabel(gridYValues, formatValue);
  }

  const yRange = yMax - yMin || 1;

  return {
    yMin,
    yMax,
    yRange,
    gridYValues,
  };
}

function chartGeometry(
  data: DataPoint[],
  svgWidth: number,
  bounds: YAxisBounds,
  formatValue: (v: number) => string,
) {
  const plotW = svgWidth - PADDING.left - PADDING.right;
  const plotH = CHART_HEIGHT - PADDING.top - PADDING.bottom;
  const { yMin, yRange, gridYValues } = computeYAxisDomain(
    data.map((point) => point.value),
    GRID_LINES,
    bounds,
    formatValue,
  );
  const toX = (index: number) =>
    PADDING.left +
    (data.length === 1 ? plotW / 2 : (index / (data.length - 1)) * plotW);
  const toY = (value: number) =>
    PADDING.top + plotH - ((value - yMin) / yRange) * plotH;
  const coordinates = data.map((point, index) => ({
    x: toX(index),
    y: toY(point.value),
  }));
  const linePath = coordinates
    .map(({ x, y }, index) => `${index === 0 ? "M" : "L"} ${x} ${y}`)
    .join(" ");

  return {
    plotW,
    plotH,
    toX,
    toY,
    linePath,
    areaPath: data.length
      ? `${linePath} L ${toX(data.length - 1)} ${PADDING.top + plotH} L ${toX(0)} ${PADDING.top + plotH} Z`
      : "",
    gridYValues,
  };
}

export default function TrendChart({
  title,
  data,
  formatValue,
  minDomain,
  maxDomain,
}: TrendChartProps) {
  const markerId = `trend-point-${useId().replace(/:/g, "")}`;
  const svgRef = useRef<SVGSVGElement>(null);
  const [tooltip, setTooltip] = useState<{
    x: number;
    y: number;
    point: DataPoint;
  } | null>(null);
  const [svgWidth, setSvgWidth] = useState(400);

  useEffect(() => {
    const node = svgRef.current;
    if (!node) return;
    setSvgWidth(node.clientWidth);
    const observer = new ResizeObserver((entries) => {
      for (const entry of entries) {
        setSvgWidth(entry.contentRect.width);
      }
    });
    observer.observe(node);
    return () => observer.disconnect();
  }, []);

  const geometry = useMemo(
    () => chartGeometry(data, svgWidth, { minDomain, maxDomain }, formatValue),
    [data, svgWidth, minDomain, maxDomain, formatValue],
  );

  if (data.length === 0) {
    return (
      <div className="rounded-lg border border-zinc-700 bg-zinc-800 p-4">
        <h3 className="text-sm font-medium text-zinc-300">{title}</h3>
        <div className="flex h-[200px] items-center justify-center text-sm text-zinc-500">
          No data available
        </div>
      </div>
    );
  }

  const {
    plotW,
    plotH,
    toX,
    toY,
    linePath,
    areaPath,
    gridYValues,
  } = geometry;

  const handleMouseMove = (e: React.MouseEvent<SVGSVGElement>) => {
    const svg = svgRef.current;
    if (!svg || data.length === 0) return;
    const rect = svg.getBoundingClientRect();
    const mx = e.clientX - rect.left;

    const position =
      plotW > 0
        ? ((mx - PADDING.left) / plotW) * (data.length - 1)
        : 0;
    const lower = Math.max(
      0,
      Math.min(data.length - 1, Math.floor(position)),
    );
    const upper = Math.min(data.length - 1, lower + 1);
    // Compare rendered distances so float roundoff keeps ties on the earlier point.
    const closest =
      Math.abs(toX(upper) - mx) < Math.abs(mx - toX(lower)) ? upper : lower;

    const pt = data[closest];
    if (!pt) return;
    setTooltip({
      x: toX(closest),
      y: toY(pt.value),
      point: pt,
    });
  };

  return (
    <div className="rounded-lg border border-zinc-700 bg-zinc-800 p-4">
      <h3 className="mb-2 text-sm font-medium text-zinc-300">{title}</h3>
      <svg
        ref={svgRef}
        width="100%"
        height={CHART_HEIGHT}
        className="overflow-visible"
        onMouseMove={handleMouseMove}
        onMouseLeave={() => setTooltip(null)}
      >
        <defs>
          <marker
            id={markerId}
            markerWidth={10}
            markerHeight={10}
            refX={5}
            refY={5}
            markerUnits="userSpaceOnUse"
          >
            <circle
              cx={5}
              cy={5}
              r={3}
              fill="rgb(59 130 246)"
              stroke="rgb(39 39 42)"
              strokeWidth={2}
            />
          </marker>
        </defs>

        {/* Grid lines */}
        {gridYValues.map((v, i) => (
          <g key={i}>
            <line
              x1={PADDING.left}
              x2={svgWidth - PADDING.right}
              y1={toY(v)}
              y2={toY(v)}
              stroke="rgb(63 63 70)" // zinc-700
              strokeDasharray="4 4"
            />
            <text
              x={PADDING.left - 8}
              y={toY(v) + 4}
              textAnchor="end"
              className="fill-zinc-500 text-[10px]"
            >
              {formatValue(v)}
            </text>
          </g>
        ))}

        {/* X-axis labels (first, middle, last) */}
        {data.length > 0 && (
          <>
            <text
              x={toX(0)}
              y={CHART_HEIGHT - 4}
              textAnchor="start"
              className="fill-zinc-500 text-[10px]"
            >
              {data[0]?.label}
            </text>
            {data.length > 2 && (
              <text
                x={toX(Math.floor(data.length / 2))}
                y={CHART_HEIGHT - 4}
                textAnchor="middle"
                className="fill-zinc-500 text-[10px]"
              >
                {data[Math.floor(data.length / 2)]?.label}
              </text>
            )}
            {data.length > 1 && (
              <text
                x={toX(data.length - 1)}
                y={CHART_HEIGHT - 4}
                textAnchor="end"
                className="fill-zinc-500 text-[10px]"
              >
                {data[data.length - 1]?.label}
              </text>
            )}
          </>
        )}

        {/* Area fill */}
        <path d={areaPath} fill="rgb(59 130 246 / 0.1)" />

        {/* Line */}
        <path
          d={linePath}
          fill="none"
          stroke="rgb(59 130 246)" // blue-500
          strokeWidth={2}
          strokeLinejoin="round"
          strokeLinecap="round"
        />

        {/* Data points */}
        <path
          data-testid="trend-points"
          data-point-count={data.length}
          d={linePath}
          fill="none"
          stroke="none"
          markerStart={`url(#${markerId})`}
          markerMid={`url(#${markerId})`}
          markerEnd={`url(#${markerId})`}
        />

        {/* Tooltip crosshair & dot */}
        {tooltip && (
          <>
            <line
              x1={tooltip.x}
              x2={tooltip.x}
              y1={PADDING.top}
              y2={PADDING.top + plotH}
              stroke="rgb(113 113 122)" // zinc-500
              strokeDasharray="2 2"
            />
            <circle
              cx={tooltip.x}
              cy={tooltip.y}
              r={5}
              fill="rgb(59 130 246)"
              stroke="rgb(24 24 27)" // zinc-900
              strokeWidth={2}
            />
          </>
        )}
      </svg>

      {/* Tooltip overlay */}
      {tooltip && (
        <div
          data-testid="trend-tooltip"
          className="pointer-events-none absolute z-10 rounded bg-zinc-700 px-2 py-1 text-xs text-zinc-100 shadow-lg"
          style={{
            left: tooltip.x,
            top: tooltip.y - 36,
            transform: "translateX(-50%)",
            position: "absolute",
          }}
        >
          {formatValue(tooltip.point.value)}
          <span className="ml-1 text-zinc-400">{tooltip.point.label}</span>
        </div>
      )}
    </div>
  );
}
