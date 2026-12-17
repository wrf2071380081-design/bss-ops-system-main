package repo

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"model_bss/internal/domain/supplier"
)

// 使用单独提供的空测试库，所有临时表随事务回滚，不读取本地业务库配置。
func TestAgentAssignmentRequirementsPostgres(t *testing.T) {
	dsn := os.Getenv("MODEL_BSS_ASSIGNMENT_EMPTY_TEST_DSN")
	if dsn == "" || testing.Short() {
		t.Skip("requires an empty PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tx := db.WithContext(ctx).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var empty bool
	require.NoError(t, tx.Raw("SELECT NOT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public')").Row().Scan(&empty))
	require.True(t, empty, "requires an empty test database")
	require.NoError(t, tx.Exec(`
		CREATE TABLE public.internal_staff(id bigint, status text, can_approve_supplier bool, name text);
		CREATE TABLE public.quote_sheet(id bigint, supplier_id bigint, version_no int, status text);
		CREATE TABLE public.supplier_profile(id bigint, subject_id bigint);
		CREATE TABLE public.supplier(id bigint, subject_id bigint);
		CREATE TABLE public.contract(subject_type text, subject_id bigint, status text, file_id text);
		CREATE TABLE public.credit_line(subject_type text, subject_id bigint);
		CREATE TABLE public.onboarding_flow(id bigint, kind text, owner_id bigint);
		CREATE TABLE public.onboarding_node(id bigint, flow_id bigint, enabled bool, node_key text, status text, assignee_id bigint);
		INSERT INTO public.internal_staff VALUES (7,'ACTIVE',true,'private'),(8,'INACTIVE',true,'inactive'),(9,'ACTIVE',false,'unqualified');
		INSERT INTO public.quote_sheet VALUES (101,11,3,'APPROVING'),(102,12,1,'APPROVING'),(103,11,2,'REJECTED');
		INSERT INTO public.supplier_profile VALUES (11,1011),(12,1012);
		INSERT INTO public.supplier VALUES (11,999),(12,998),(21,1011);
		INSERT INTO public.contract VALUES ('SUPPLIER',11,'ARCHIVED','other'),('SUPPLIER',12,'ARCHIVED','other'),('SUPPLIER',21,'PROCESSING','');
		INSERT INTO public.credit_line VALUES ('CUSTOMER',21);
	`).Error)
	s := supplier.NewApproveService(NewApproveRepo(tx))
	scope := supplier.OwnerScope{StaffID: 7}
	for _, id := range []int64{8, 9, 10} {
		_, err := s.AgentAssignmentRequirements(ctx, 101, supplier.OwnerScope{StaffID: id})
		require.ErrorIs(t, err, supplier.ErrQuoteScopeForbidden)
	}
	_, err = s.AgentAssignmentRequirements(ctx, 103, scope)
	require.ErrorIs(t, err, supplier.ErrQuoteNotApprovable)
	_, err = s.AgentAssignmentRequirements(ctx, 404, scope)
	require.ErrorIs(t, err, supplier.ErrQuoteNotFound)
	check := func(id int64, version int, kind string) {
		t.Helper()
		got, err := s.AgentAssignmentRequirements(ctx, id, scope)
		require.NoError(t, err)
		require.Equal(t, &supplier.AgentQuoteAssignment{
			QuoteID: id, VersionNo: version, TechRequired: true, BusinessRequired: kind == "NONE", CoverageKind: kind,
		}, got)
	}
	check(101, 3, "NONE")
	check(102, 1, "NONE")
	require.NoError(t, tx.Exec(`
		INSERT INTO public.onboarding_flow VALUES (1,'SUPPLIER',21);
		INSERT INTO public.onboarding_node VALUES (1,1,true,'CONTRACT','IN_PROGRESS',7);
	`).Error)
	check(101, 3, "FLOW")
	require.NoError(t, tx.Exec("UPDATE public.onboarding_node SET status = 'COMPLETED'").Error)
	check(101, 3, "FLOW")
	require.NoError(t, tx.Exec("INSERT INTO public.credit_line VALUES ('SUPPLIER',21)").Error)
	check(101, 3, "CREDIT")
	require.NoError(t, tx.Exec("UPDATE public.contract SET file_id = 'file' WHERE subject_id = 21").Error)
	require.NoError(t, tx.Exec("UPDATE public.quote_sheet SET version_no = 4 WHERE id = 101").Error)
	check(101, 4, "DOCUMENT")
}
