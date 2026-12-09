// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kate-0713/linnet/internal/auth/authdb"
)

func TestPlanSync(t *testing.T) {
	it, fac, hr := uuid.New(), uuid.New(), uuid.New()
	tech, req, admin := uuid.New(), uuid.New(), uuid.New()
	mappings := []authdb.ProviderMappingsRow{
		{DepartmentID: it, GroupName: "Helpdesk", RoleID: tech, Precedence: 10},
		{DepartmentID: it, GroupName: "CN=IT Admins,OU=Groups,DC=example,DC=org", RoleID: admin, Precedence: 20},
		{DepartmentID: it, GroupName: "Staff", RoleID: req, Precedence: 0},
		{DepartmentID: fac, GroupName: "Staff", RoleID: req, Precedence: 0},
	}
	type want struct {
		op   syncOp
		dept uuid.UUID
		role uuid.UUID
	}
	tests := []struct {
		name    string
		groups  []string
		current map[uuid.UUID]membership
		want    []want
	}{
		{"new user in two groups gets the higher precedence", []string{"staff", "helpdesk"}, nil,
			[]want{{opAdd, it, tech}, {opAdd, fac, req}}},
		{"DN match, any case", []string{"cn=it admins,ou=groups,dc=example,dc=org"}, nil,
			[]want{{opAdd, it, admin}}},
		{"promotion", []string{"Staff", "Helpdesk"}, map[uuid.UUID]membership{it: {role: req}, fac: {role: req}},
			[]want{{opChange, it, tech}}},
		{"left every group", nil, map[uuid.UUID]membership{it: {role: tech}, fac: {role: req}},
			[]want{{opRemove, it, uuid.Nil}, {opRemove, fac, uuid.Nil}}},
		{"manual memberships are never touched", nil, map[uuid.UUID]membership{it: {role: admin, manual: true}},
			nil},
		{"manual wins over a mapped group", []string{"Helpdesk"}, map[uuid.UUID]membership{it: {role: req, manual: true}},
			nil},
		{"departments without mappings are left alone", nil, map[uuid.UUID]membership{hr: {role: req}},
			nil},
		{"unchanged", []string{"Helpdesk", "Staff"}, map[uuid.UUID]membership{it: {role: tech}, fac: {role: req}},
			nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []want
			for _, c := range planSync(mappings, tt.groups, tt.current) {
				got = append(got, want(c))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("plan = %v, want %v", got, tt.want)
			}
		})
	}
}
