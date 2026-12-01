import { BaseEdge, EdgeLabelRenderer, getBezierPath } from '@xyflow/react';
import { createContext, memo, useContext } from 'react';
import { cx } from '../ui';

/*
 * O enlace: Bézier cinza como as conexões do n8n. No menor caminho ganha a cor
 * do acento e a seta; o alternativo é tracejado e só mostra o custo no hover.
 * O rótulo é clicável (seleciona o enlace).
 */

export const EdgeUi = createContext({ hovered: null, select: () => {} });

function LinkEdge({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data, selected, markerEnd }) {
  const { hovered, select } = useContext(EdgeUi);
  let path;
  let labelX;
  let labelY;
  if (data.line) {
    // Malha: reta de caixa a caixa.
    const { sx, sy, tx, ty } = data.line;
    path = `M ${sx},${sy} L ${tx},${ty}`;
    [labelX, labelY] = [(sx + tx) / 2, (sy + ty) / 2];
  } else if (data.bulge) {
    // Mesma coluna: arco pela direita, tão largo quanto a distância pede.
    const reach = 46 + Math.abs(targetY - sourceY) * 0.28;
    path = `M ${sourceX},${sourceY} C ${sourceX + reach},${sourceY} ${targetX + reach},${targetY} ${targetX},${targetY}`;
    [labelX, labelY] = [(sourceX + targetX) / 2 + reach * 0.75, (sourceY + targetY) / 2];
  } else {
    [path, labelX, labelY] = getBezierPath({ sourceX, sourceY, sourcePosition, targetX, targetY, targetPosition });
  }
  const on = selected || hovered === id || data.lit;
  // Só o menor caminho mostra o custo o tempo todo; os demais, no hover ou na seleção.
  const quiet = data.kind !== 'spt';
  return (
    <>
      <BaseEdge id={id} path={path} interactionWidth={22} markerEnd={markerEnd} className={cx('n8n-edge', `k-${data.kind}`, (selected || hovered === id) && 'on', data.dim && 'dim')} />
      <EdgeLabelRenderer>
        <button
          type="button"
          className={cx('n8n-edge-label nodrag nopan', `k-${data.kind}`, on && 'on', quiet && !on && 'quiet', data.dim && 'dim')}
          style={{ transform: `translate(-50%, -50%) translate(${labelX}px, ${labelY}px)` }}
          onClick={() => select(id)}
        >
          {data.tag && <b>{data.tag}</b>}
          {data.label}
        </button>
      </EdgeLabelRenderer>
    </>
  );
}

export const edgeTypes = { link: memo(LinkEdge) };
