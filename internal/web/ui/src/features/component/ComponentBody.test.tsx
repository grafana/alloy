import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { describe, expect, it } from 'vitest';

import { StmtType, ValueType } from '../alloy-syntax-js/types';
import ComponentBody from './ComponentBody';
import type { PartitionedBody } from './types';

const partition: PartitionedBody = {
  key: ['Debug info'],
  displayName: ['Debug info'],
  attrs: [
    { type: StmtType.ATTR, name: 'component', value: { type: ValueType.STRING, value: 'module.a/variable.append.item' } },
    { type: StmtType.ATTR, name: 'order', value: { type: ValueType.NUMBER, value: 1 } },
  ],
  inner: [],
};

const renderBody = (props: { linkComponents?: boolean }, path = '/component/x') =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <ComponentBody partition={partition} {...props} />
    </MemoryRouter>
  );

describe('ComponentBody', () => {
  it('shows the component attribute as text by default', () => {
    renderBody({});

    expect(screen.queryByRole('link')).not.toBeInTheDocument();
    expect(screen.getByText('"module.a/variable.append.item"')).toBeInTheDocument();
  });

  it('links the component attribute to the component page when asked to', () => {
    renderBody({ linkComponents: true });

    expect(screen.getByRole('link', { name: 'module.a/variable.append.item' })).toHaveAttribute(
      'href',
      '/component/module.a/variable.append.item'
    );
    // Other attributes stay plain.
    expect(screen.getAllByRole('link')).toHaveLength(1);
  });

  it('keeps the remotecfg prefix in the link', () => {
    renderBody({ linkComponents: true }, '/remotecfg/component/x');

    expect(screen.getByRole('link', { name: 'module.a/variable.append.item' })).toHaveAttribute(
      'href',
      '/remotecfg/component/module.a/variable.append.item'
    );
  });
});
