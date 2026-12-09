package collector

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/tools/txtar"

	"github.com/grafana/alloy/internal/component/database_observability"
)

func stringPtr(s string) *string {
	return &s
}

func floatPtr(f float64) *float64 {
	return &f
}

func accessTypePtr(a database_observability.ExplainPlanAccessType) *database_observability.ExplainPlanAccessType {
	return &a
}

func joinAlgorithmPtr(a database_observability.ExplainPlanJoinAlgorithm) *database_observability.ExplainPlanJoinAlgorithm {
	return &a
}

func loadShowPlanFixture(t *testing.T, name string) []byte {
	t.Helper()

	archive, err := txtar.ParseFile(fmt.Sprintf("./testdata/explain_plan/%s.txtar", name))
	require.NoError(t, err)
	require.Len(t, archive.Files, 1)
	require.Equal(t, fmt.Sprintf("%s.xml", name), archive.Files[0].Name)
	return archive.Files[0].Data
}

func TestNewExplainPlanOutputFromShowPlanXML(t *testing.T) {
	tests := []struct {
		fixture string
		want    database_observability.ExplainPlanNode
	}{
		{
			fixture: "nested_loop_seek_and_scan",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationNestedLoopJoin,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 12,
					EstimatedCost: floatPtr(0.03),
					JoinAlgorithm: joinAlgorithmPtr(database_observability.ExplainPlanJoinAlgorithmNestedLoop),
					JoinType:      stringPtr("Inner Join"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationIndexScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 8,
							EstimatedCost: floatPtr(0.012),
							TableName:     stringPtr("Orders"),
							KeyUsed:       stringPtr("PK_Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
							Condition:     stringPtr("[dbo].[Orders].[Total]>(?)"),
						},
					},
					{
						Operation: database_observability.ExplainPlanOutputOperationIndexScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 1,
							EstimatedCost: floatPtr(0.003),
							TableName:     stringPtr("Customers"),
							KeyUsed:       stringPtr("PK_Customers"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeEqRef),
						},
					},
				},
			},
		},
		{
			fixture: "hash_match_join",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationHashJoin,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 500,
					EstimatedCost: floatPtr(0.1),
					JoinAlgorithm: joinAlgorithmPtr(database_observability.ExplainPlanJoinAlgorithmHash),
					JoinType:      stringPtr("Inner Join"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 1000,
							EstimatedCost: floatPtr(0.5),
							TableName:     stringPtr("Customers"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.6),
							TableName:     stringPtr("Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "hash_match_aggregate",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationGroupingOperation,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 300,
					EstimatedCost: floatPtr(0.3),
					GroupByKeys:   []string{"CustomerId"},
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.6),
							TableName:     stringPtr("Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "sort_and_top",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationTop,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 10,
					EstimatedCost: floatPtr(0.05),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationOrderingOperation,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.05),
							SortKeys:      []string{"OrderDate"},
						},
						Children: []database_observability.ExplainPlanNode{
							{
								Operation: database_observability.ExplainPlanOutputOperationTableScan,
								Details: database_observability.ExplainPlanNodeDetails{
									EstimatedRows: 2000,
									EstimatedCost: floatPtr(0.6),
									TableName:     stringPtr("Orders"),
									AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
								},
							},
						},
					},
				},
			},
		},
		{
			fixture: "compute_scalar_with_filter",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationComputeScalar,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 80,
					EstimatedCost: floatPtr(0.01),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationFilter,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 80,
							EstimatedCost: floatPtr(0.04),
							Condition:     stringPtr("[dbo].[Orders].[Total]>(?)"),
						},
						Children: []database_observability.ExplainPlanNode{
							{
								Operation: database_observability.ExplainPlanOutputOperationTableScan,
								Details: database_observability.ExplainPlanNodeDetails{
									EstimatedRows: 2000,
									EstimatedCost: floatPtr(0.5),
									TableName:     stringPtr("Orders"),
									AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
								},
							},
						},
					},
				},
			},
		},
		{
			fixture: "concatenation",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationUnion,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 1500,
					EstimatedCost: floatPtr(0.2),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 1000,
							EstimatedCost: floatPtr(0.5),
							TableName:     stringPtr("ActiveCustomers"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 500,
							EstimatedCost: floatPtr(0.4),
							TableName:     stringPtr("ArchivedCustomers"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "warnings",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationHashJoin,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 2000000,
					EstimatedCost: floatPtr(44.1),
					JoinAlgorithm: joinAlgorithmPtr(database_observability.ExplainPlanJoinAlgorithmHash),
					JoinType:      stringPtr("Inner Join"),
					Warnings:      []string{"no join predicate (cartesian product)", "spilled to tempdb"},
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 1000,
							EstimatedCost: floatPtr(0.5),
							TableName:     stringPtr("Customers"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.6),
							TableName:     stringPtr("Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
							Warnings:      []string{"columns with no statistics"},
						},
					},
				},
			},
		},
		{
			fixture: "unmodeled_operator",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationUnknown,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows:        50,
					EstimatedCost:        floatPtr(0.03),
					UnrecognizedOperator: stringPtr("Bitmap"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.1),
							TableName:     stringPtr("Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "insert_operator",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationInsert,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 500,
					EstimatedCost: floatPtr(0.3),
					TableName:     stringPtr("Orders"),
					KeyUsed:       stringPtr("PK_Orders"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 500,
							EstimatedCost: floatPtr(0.5),
							TableName:     stringPtr("StagingOrders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "update_operator",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationUpdate,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 1,
					EstimatedCost: floatPtr(0.05),
					TableName:     stringPtr("Orders"),
					Condition:     stringPtr("[dbo].[Orders].[OrderId]=(?)"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.1),
							TableName:     stringPtr("Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "assert_operator",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationAssert,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 1,
					EstimatedCost: floatPtr(0.01),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationInsert,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 1,
							EstimatedCost: floatPtr(10.24),
							TableName:     stringPtr("ReadingListBooks"),
							KeyUsed:       stringPtr("PK_ReadingListBooks"),
						},
						Children: []database_observability.ExplainPlanNode{
							{
								Operation: database_observability.ExplainPlanOutputOperationTableScan,
								Details: database_observability.ExplainPlanNodeDetails{
									EstimatedRows: 2000,
									EstimatedCost: floatPtr(0.5),
									TableName:     stringPtr("ReadingLists"),
									AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
								},
							},
						},
					},
				},
			},
		},
		{
			fixture: "unmodeled_hash_match_logical_op",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationUnknown,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows:        300,
					EstimatedCost:        floatPtr(0.3),
					UnrecognizedOperator: stringPtr("Hash Match (Flow Distinct)"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.6),
							TableName:     stringPtr("Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "top_sort",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationOrderingOperation,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 10,
					EstimatedCost: floatPtr(0.05),
					SortKeys:      []string{"c1"},
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.1),
							TableName:     stringPtr("t1"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "eager_spool",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationSpool,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 2000,
					EstimatedCost: floatPtr(0.1),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.1),
							TableName:     stringPtr("t1"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "lazy_spool",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationSpool,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 2000,
					EstimatedCost: floatPtr(0.1),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationTableScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 2000,
							EstimatedCost: floatPtr(0.1),
							TableName:     stringPtr("t1"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
						},
					},
				},
			},
		},
		{
			fixture: "unmodeled_wrapper_nested",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationUnknown,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows:        2000,
					EstimatedCost:        floatPtr(0.1),
					UnrecognizedOperator: stringPtr("Segment"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationUnknown,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows:        2000,
							EstimatedCost:        floatPtr(0.1),
							UnrecognizedOperator: stringPtr("Bitmap"),
						},
						Children: []database_observability.ExplainPlanNode{
							{
								Operation: database_observability.ExplainPlanOutputOperationTableScan,
								Details: database_observability.ExplainPlanNodeDetails{
									EstimatedRows: 2000,
									EstimatedCost: floatPtr(0.1),
									TableName:     stringPtr("t1"),
									AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeAll),
								},
							},
						},
					},
				},
			},
		},
		{
			fixture: "stmt_cursor",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationIndexScan,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 1,
					EstimatedCost: floatPtr(0.003),
					TableName:     stringPtr("open_orders (cursor worktable)"),
					KeyUsed:       stringPtr("CWT_PrimaryKey"),
					AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationInsert,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 40,
							EstimatedCost: floatPtr(0.01),
							TableName:     stringPtr("open_orders (cursor worktable)"),
							KeyUsed:       stringPtr("CWT_PrimaryKey"),
						},
						Children: []database_observability.ExplainPlanNode{
							{
								Operation: database_observability.ExplainPlanOutputOperationDuplicatesRemoval,
								Details: database_observability.ExplainPlanNodeDetails{
									EstimatedRows: 40,
									EstimatedCost: floatPtr(0.015),
									SortKeys:      []string{"CustomerID"},
								},
								Children: []database_observability.ExplainPlanNode{
									{
										Operation: database_observability.ExplainPlanOutputOperationIndexScan,
										Details: database_observability.ExplainPlanNodeDetails{
											EstimatedRows: 120,
											EstimatedCost: floatPtr(0.025),
											TableName:     stringPtr("Orders"),
											KeyUsed:       stringPtr("PK_Orders"),
											AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
											Condition:     stringPtr("[Shop].[dbo].[Orders].[Status]=N?"),
										},
									},
								},
							},
						},
					},
				},
			},
		},
		{
			fixture: "stmt_cursor_keyset",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationNestedLoopJoin,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 1,
					EstimatedCost: floatPtr(0.0004),
					JoinAlgorithm: joinAlgorithmPtr(database_observability.ExplainPlanJoinAlgorithmNestedLoop),
					JoinType:      stringPtr("Inner Join"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationIndexScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 1,
							EstimatedCost: floatPtr(0.0033),
							TableName:     stringPtr("customer_orders (cursor worktable)"),
							KeyUsed:       stringPtr("CWT_PrimaryKey"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
						},
						Children: []database_observability.ExplainPlanNode{
							{
								Operation: database_observability.ExplainPlanOutputOperationInsert,
								Details: database_observability.ExplainPlanNodeDetails{
									EstimatedRows: 15,
									EstimatedCost: floatPtr(0.014),
									TableName:     stringPtr("customer_orders (cursor worktable)"),
									KeyUsed:       stringPtr("CWT_PrimaryKey"),
								},
								Children: []database_observability.ExplainPlanNode{
									{
										Operation: database_observability.ExplainPlanOutputOperationIndexScan,
										Details: database_observability.ExplainPlanNodeDetails{
											EstimatedRows: 15,
											EstimatedCost: floatPtr(0.006),
											TableName:     stringPtr("Orders"),
											KeyUsed:       stringPtr("IX_Orders_CustomerID"),
											AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
										},
									},
								},
							},
						},
					},
					{
						Operation: database_observability.ExplainPlanOutputOperationIndexScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 1,
							EstimatedCost: floatPtr(0.0033),
							TableName:     stringPtr("Orders"),
							KeyUsed:       stringPtr("PK_Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
						},
					},
				},
			},
		},
		{
			fixture: "stmt_cursor_fetch_only",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationIndexScan,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 1,
					EstimatedCost: floatPtr(0.0033),
					TableName:     stringPtr("Orders"),
					KeyUsed:       stringPtr("PK_Orders"),
					AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
					Condition:     stringPtr("[Shop].[dbo].[Orders].[Status]=N?"),
				},
			},
		},
		{
			fixture: "stmt_cursor_no_worktable_read",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationInsert,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 40,
					EstimatedCost: floatPtr(0.01),
					KeyUsed:       stringPtr("CWT_RenamedKey"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationIndexScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 40,
							EstimatedCost: floatPtr(0.02),
							TableName:     stringPtr("Orders"),
							KeyUsed:       stringPtr("PK_Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
						},
					},
				},
			},
		},
		{
			fixture: "stmt_cursor_populate_only",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationInsert,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 25,
					EstimatedCost: floatPtr(0.008),
					TableName:     stringPtr("order_snapshot (cursor worktable)"),
					KeyUsed:       stringPtr("CWT_PrimaryKey"),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationIndexScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 25,
							EstimatedCost: floatPtr(0.012),
							TableName:     stringPtr("Orders"),
							KeyUsed:       stringPtr("PK_Orders"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
						},
					},
				},
			},
		},
		{
			fixture: "stmt_cond",
			want: database_observability.ExplainPlanNode{
				Operation: database_observability.ExplainPlanOutputOperationComputeScalar,
				Details: database_observability.ExplainPlanNodeDetails{
					EstimatedRows: 1,
					EstimatedCost: floatPtr(0.005),
				},
				Children: []database_observability.ExplainPlanNode{
					{
						Operation: database_observability.ExplainPlanOutputOperationIndexScan,
						Details: database_observability.ExplainPlanNodeDetails{
							EstimatedRows: 1,
							EstimatedCost: floatPtr(0.015),
							TableName:     stringPtr("sysschobjs"),
							KeyUsed:       stringPtr("clst"),
							AccessType:    accessTypePtr(database_observability.ExplainPlanAccessTypeIndex),
							Condition:     stringPtr("OBJECTPROPERTY([MyDb].[sys].[sysschobjs].[id],N?)=(?)"),
						},
					},
				},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.fixture, func(t *testing.T) {
			xmlData := loadShowPlanFixture(t, test.fixture)
			got, err := newExplainPlanOutputFromShowPlanXML(xmlData)
			require.NoError(t, err)
			require.Equal(t, test.want, *got)
		})
	}
}

func TestNewExplainPlanOutputFromShowPlanXML_Errors(t *testing.T) {
	t.Run("invalid xml", func(t *testing.T) {
		_, err := newExplainPlanOutputFromShowPlanXML([]byte("not xml"))
		require.Error(t, err)
	})

	t.Run("no statements", func(t *testing.T) {
		_, err := newExplainPlanOutputFromShowPlanXML([]byte(`<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan"><BatchSequence><Batch><Statements></Statements></Batch></BatchSequence></ShowPlanXML>`))
		require.ErrorContains(t, err, "showplan xml has no statements")
	})

	t.Run("unsupported statement type", func(t *testing.T) {
		_, err := newExplainPlanOutputFromShowPlanXML([]byte(`<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan"><BatchSequence><Batch><Statements><StmtReceive StatementType="RECEIVE" /></Statements></Batch></BatchSequence></ShowPlanXML>`))
		require.ErrorContains(t, err, `unsupported showplan statement type "StmtReceive"`)
	})

	t.Run("stmt_cond without query plan", func(t *testing.T) {
		_, err := newExplainPlanOutputFromShowPlanXML([]byte(`<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan"><BatchSequence><Batch><Statements><StmtCond><Condition /><Then><Statements /></Then></StmtCond></Statements></Batch></BatchSequence></ShowPlanXML>`))
		require.ErrorContains(t, err, "showplan xml has no root RelOp")
	})

	for _, test := range []struct {
		name       string
		operations string
	}{
		{name: "without operations"},
		{name: "without a root operator", operations: `<Operation OperationType="FetchQuery"><QueryPlan /></Operation>`},
	} {
		t.Run("stmt_cursor "+test.name, func(t *testing.T) {
			showPlan := fmt.Sprintf(`<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan">
  <BatchSequence><Batch><Statements><StmtCursor><CursorPlan>%s</CursorPlan></StmtCursor></Statements></Batch></BatchSequence>
</ShowPlanXML>`, test.operations)
			_, err := newExplainPlanOutputFromShowPlanXML([]byte(showPlan))
			require.ErrorContains(t, err, "showplan xml cursor has no operation plans")
		})
	}
}

func TestRelOpToExplainPlanNodeClampsNegativeIncrementalCost(t *testing.T) {
	node := relOpToExplainPlanNode(xmlRelOp{
		PhysicalOp:                "Nested Loops",
		LogicalOp:                 "Inner Join",
		EstimateRows:              "1",
		EstimatedTotalSubtreeCost: "0.5",
		NestedLoops: &xmlOpChildren{
			RelOp: []xmlRelOp{
				{
					PhysicalOp:                "Table Scan",
					EstimateRows:              "1",
					EstimatedTotalSubtreeCost: "0.6",
					TableScan:                 &xmlIndexScan{},
				},
			},
		},
	})

	require.NotNil(t, node.Details.EstimatedCost)
	require.Zero(t, *node.Details.EstimatedCost)
	require.Len(t, node.Children, 1)
	require.InDelta(t, 0.6, *node.Children[0].Details.EstimatedCost, 0.000001)
}
