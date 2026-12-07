import { Fragment } from 'react';
import { Link, useLocation } from 'react-router';

import { ValueType } from '../alloy-syntax-js/types';
import AsyncStringifiedValue from './AsyncStringifiedValue';
import styles from './ComponentView.module.css';
import Table from './Table';
import { type PartitionedBody } from './types';

interface ComponentBodyProps {
  partition: PartitionedBody;
  /**
   * linkComponents makes the value of an attribute named "component" a link to
   * the page of the component with that ID. Components use it in their debug
   * info to point at other components, like the contributors of a variable.
   */
  linkComponents?: boolean;
}

const TABLEHEADERS = ['Name', 'Value'];

const ComponentBody = ({ partition, linkComponents }: ComponentBodyProps) => {
  const location = useLocation();
  const urlPrefix = location.pathname.startsWith('/remotecfg') ? '/remotecfg' : '';
  const sectionClass = partition.key.length === 1 ? '' : styles.nested;

  const renderTableData = () => {
    return partition.attrs.map(({ name, value }) => {
      return (
        <tr key={name}>
          <td className={styles.nameColumn}>{name}</td>
          <td>
            {linkComponents && name === 'component' && value.type === ValueType.STRING ? (
              <Link to={urlPrefix + '/component/' + value.value}>{value.value}</Link>
            ) : (
              <pre className={styles.pre}>
                <code>
                  <AsyncStringifiedValue value={value} />
                </code>
              </pre>
            )}
          </td>
        </tr>
      );
    });
  };

  return (
    <>
      <section id={partition.key.join('-')} className={sectionClass}>
        {
          // If the partition only has 1 key, then make it an h2.
          // Otherwise, make it an h3.
          partition.displayName.length === 1 ? (
            <h2>{partition.displayName}</h2>
          ) : (
            <h3>
              {partition.displayName.map((val, idx) => {
                return (
                  <Fragment key={val}>
                    <span>{val}</span>
                    {idx + 1 < partition.key.length && <span> / </span>}
                  </Fragment>
                );
              })}
            </h3>
          )
        }
        <div className={styles.sectionContent}>
          {partition.attrs.length === 0 ? (
            <em className={styles.informative}>(No set attributes in this block)</em>
          ) : (
            <div className={styles.list}>
              <Table tableHeaders={TABLEHEADERS} renderTableData={renderTableData} style={{ width: '210px' }} />
            </div>
          )}
        </div>
      </section>
      {partition.inner.map((body) => {
        return <ComponentBody key={body.key.join('.')} partition={body} linkComponents={linkComponents} />;
      })}
    </>
  );
};

export default ComponentBody;
