package sync_test

import (
	"regexp"
	"testing"

	"github.com/alecthomas/assert/v2"
	"github.com/uselagoon/lagoon-opensearch-sync/internal/opensearch"
	"github.com/uselagoon/lagoon-opensearch-sync/internal/sync"
)

func TestFilterRolesIgnorePattern(t *testing.T) {
	roles := map[string]opensearch.Role{
		"custom_role":     {},
		"security_reader": {},
		"audit_reader":    {},
		"drupal-role":     {},
		"my-security_app": {},
	}
	var testCases = map[string]struct {
		ignore *regexp.Regexp
		expect []string
	}{
		"no pattern keeps the custom_ prefix behaviour": {
			ignore: nil,
			expect: []string{"audit_reader", "drupal-role", "my-security_app",
				"security_reader"},
		},
		"anchored pattern": {
			ignore: regexp.MustCompile(`^security_`),
			expect: []string{"audit_reader", "drupal-role", "my-security_app"},
		},
		"alternation": {
			ignore: regexp.MustCompile(`^(security|audit)_`),
			expect: []string{"drupal-role", "my-security_app"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(tt *testing.T) {
			filtered := sync.FilterRoles(roles, tc.ignore)
			var got []string
			for name := range filtered {
				got = append(got, name)
			}
			assert.Equal(tt, len(tc.expect), len(got), "count")
			for _, name := range tc.expect {
				_, ok := filtered[name]
				assert.True(tt, ok, name)
			}
		})
	}
}

func TestFilterRolesMappingIgnorePattern(t *testing.T) {
	mapping := opensearch.RoleMapping{
		RoleMappingPermissions: opensearch.RoleMappingPermissions{
			Users: []string{"test-user"},
		},
	}
	rolesMapping := map[string]opensearch.RoleMapping{
		"custom_role":     mapping,
		"security_reader": mapping,
		"drupal-role":     mapping,
	}
	filtered := sync.FilterRolesMapping(rolesMapping, map[string]opensearch.Role{},
		regexp.MustCompile(`^security_`))
	assert.Equal(t, map[string]opensearch.RoleMapping{"drupal-role": mapping},
		filtered)
}
