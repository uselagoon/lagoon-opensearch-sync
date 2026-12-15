package sync

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/uselagoon/lagoon-opensearch-sync/internal/keycloak"
	"github.com/uselagoon/lagoon-opensearch-sync/internal/opensearch"
	"go.uber.org/zap"
)

// roleIgnorePrefix is the name prefix of roles and rolesmapping which are always
// ignored by the sync.
const roleIgnorePrefix = "custom_"

// generateIndexPermissionPatterns returns a slice of index pattern strings
// in regular expressions format generated from the given slice of project IDs.
// https://www.elastic.co/guide/en/elasticsearch/reference/7.10/defining-roles.html#roles-indices-priv
func generateIndexPermissionPatterns(
	log *zap.Logger,
	pids []int,
	projectNames map[int]string,
) []string {
	var patterns []string
	for _, pid := range pids {
		name, ok := projectNames[pid]
		if !ok {
			// If you see this warning it means that a project ID appears in the
			// kc_group_projects table that does not appear in the projects table in
			// the Lagoon API DB.
			// This is likely a bug in Lagoon causing loss of referential integrity,
			// as there is no foreign key constraint to enforce valid project IDs in
			// the group mapping.
			log.Warn("invalid project ID when generating index permission patterns",
				zap.Int("projectID", pid))
			continue
		}
		patterns = append(patterns,
			fmt.Sprintf(`application-logs-%s-_-*`, name),
			fmt.Sprintf(`container-logs-%s-_-*`, name),
			fmt.Sprintf(`lagoon-logs-%s-_-*`, name),
			fmt.Sprintf(`router-logs-%s-_-*`, name),
		)
	}
	return patterns
}

// isProjectGroup inspects the given group to determine if it is a
// project-default-group type.
func isProjectGroup(log *zap.Logger, group keycloak.Group) bool {
	t, ok := group.Attributes["type"]
	if !ok {
		return false
	}
	if len(t) != 1 {
		log.Debug(`group attribute "type" invalid`,
			zap.String("group name", group.Name), zap.Int("attribute length", len(t)))
		return false
	}
	if t[0] != "project-default-group" {
		log.Debug(`group attribute "type" unknown`,
			zap.String("group name", group.Name), zap.String("type", t[0]))
		return false
	}
	return true
}

// isLagoonGroup inspects the given group to determine if it is a Lagoon group.
//
// It checks if the group ID appears in the groupProjectsMap.
func isLagoonGroup(
	group keycloak.Group,
	groupProjectsMap map[string][]int,
) bool {
	_, ok := groupProjectsMap[group.ID]
	return ok
}

// generateProjectRole constructs an opensearch.Role from the given
// project ID and project name.
func generateProjectRole(
	id int,
	name string,
) (string, *opensearch.Role) {
	return fmt.Sprintf("p%d", id), &opensearch.Role{
		RolePermissions: opensearch.RolePermissions{
			// use an empty slice instead of omitting this entirely because the
			// Opensearch API errors if this field is omitted.
			ClusterPermissions: []string{},
			IndexPermissions: []opensearch.IndexPermission{
				{
					AllowedActions: []string{
						"read",
						"indices:monitor/settings/get",
					},
					IndexPatterns: []string{
						fmt.Sprintf(`application-logs-%s-_-*`, name),
						fmt.Sprintf(`container-logs-%s-_-*`, name),
						fmt.Sprintf(`lagoon-logs-%s-_-*`, name),
						fmt.Sprintf(`router-logs-%s-_-*`, name),
					},
					MaskedFields: []string{},
				},
			},
			TenantPermissions: []opensearch.TenantPermission{
				{
					AllowedActions: []string{"kibana_all_read"},
					TenantPatterns: []string{"global_tenant"},
				},
			},
		},
	}
}

// generateRegularGroupRole constructs an opensearch.Role from the given
// keycloak group corresponding to a Lagoon group.
func generateRegularGroupRole(
	log *zap.Logger,
	group keycloak.Group,
	projectNames map[int]string,
	groupProjectsMap map[string][]int,
) (string, *opensearch.Role, error) {
	pids, ok := groupProjectsMap[group.ID]
	if !ok {
		return "", nil, fmt.Errorf("missing project group ID %s in groupProjectsMap",
			group.ID)
	}
	// calculate index patterns from project IDs
	indexPatterns := generateIndexPermissionPatterns(log, pids, projectNames)
	// the Opensearch API is picky about the structure of create group requests,
	// so ensure that the index_permissions field is only set if there are any
	// index patterns. Also it cannot be omitted, so can't be nil.
	var indexPermissions []opensearch.IndexPermission
	if len(indexPatterns) == 0 {
		indexPermissions = []opensearch.IndexPermission{}
	} else {
		indexPermissions = []opensearch.IndexPermission{
			{
				AllowedActions: []string{
					"read",
					"indices:monitor/settings/get",
				},
				IndexPatterns: indexPatterns,
				MaskedFields:  []string{},
			},
		}
	}
	return group.Name, &opensearch.Role{
		RolePermissions: opensearch.RolePermissions{
			// Allow users to read and download Reports
			// https://github.com/opensearch-project/security/blob/2.7.0.0/config/
			// 		roles.yml#L126-L132
			ClusterPermissions: []string{
				"cluster:admin/opendistro/reports/instance/list",
				"cluster:admin/opendistro/reports/instance/get",
				"cluster:admin/opendistro/reports/menu/download",
			},
			IndexPermissions: indexPermissions,
			TenantPermissions: []opensearch.TenantPermission{
				{
					AllowedActions: []string{"kibana_all_write"},
					TenantPatterns: []string{group.Name},
				},
			},
		},
	}, nil
}

// generateRoles returns a slice of roles generated from the given slice of
// keycloak Groups, and the projectNames map.
//
// Any groups which are not recognized as either project groups or regular
// Lagoon groups are ignored.
//
// All projectNames map entries generate a single role.
func generateRoles(
	log *zap.Logger,
	groups []keycloak.Group,
	projectNames map[int]string,
	groupProjectsMap map[string][]int,
) map[string]opensearch.Role {
	roles := map[string]opensearch.Role{}
	var name string
	var role *opensearch.Role
	var err error
	for _, group := range groups {
		if isLagoonGroup(group, groupProjectsMap) && !isProjectGroup(log, group) {
			name, role, err =
				generateRegularGroupRole(log, group, projectNames, groupProjectsMap)
			if err != nil {
				log.Warn("couldn't generate role for regular group",
					zap.String("group name", group.Name), zap.Error(err))
				continue
			}
		}
		if role != nil {
			roles[name] = *role
		}
	}
	for pid, pname := range projectNames {
		name, role = generateProjectRole(pid, pname)
		roles[name] = *role
	}
	return roles
}

// calculateRoleDiff returns a map of opensearch roles which should be created,
// and a slice of role names which should be deleted, in order to reconcile
// existing with required.
func calculateRoleDiff(existing, required map[string]opensearch.Role) (
	map[string]opensearch.Role, []string) {
	// calculate roles to create
	toCreate := map[string]opensearch.Role{}
	for name, rRole := range required {
		eRole, ok := existing[name]
		if !ok || !rolesEqual(eRole, rRole) {
			toCreate[name] = rRole
		}
	}
	// calculate roles to delete
	var toDelete []string
	for name, eRole := range existing {
		rRole, ok := required[name]
		if !ok || !rolesEqual(rRole, eRole) {
			// don't delete unnecessarily. create action in opensearch is actually
			// create/replace.
			// https://opensearch.org/docs/2.2/security-plugin/access-control
			// 	/api#create-role
			if _, ok := toCreate[name]; !ok {
				toDelete = append(toDelete, name)
			}
		}
	}
	return toCreate, toDelete
}

// ignoreName returns true if the given role or rolemapping name has the
// built-in custom prefix, or matches the optional ignore pattern.
func ignoreName(name string, ignore *regexp.Regexp) bool {
	return strings.HasPrefix(name, roleIgnorePrefix) ||
		(ignore != nil && ignore.MatchString(name))
}

// given a map of opensearch roles, return those that are not static,
// reserved, custom, or matched by the ignore pattern.
func filterRoles(
	roles map[string]opensearch.Role,
	ignore *regexp.Regexp,
) map[string]opensearch.Role {
	valid := map[string]opensearch.Role{}
	for name, role := range roles {
		if role.Static || role.Reserved || ignoreName(name, ignore) {
			continue
		}
		valid[name] = role
	}
	return valid
}

// syncRoles reconciles Opensearch roles with Lagoon keycloak and projects.
func syncRoles(
	ctx context.Context,
	log *zap.Logger,
	groups []keycloak.Group,
	projectNames map[int]string,
	roles map[string]opensearch.Role,
	groupProjectsMap map[string][]int,
	o OpensearchService,
	dryRun bool,
	ignore *regexp.Regexp,
) {
	// ignore non-lagoon roles
	existing := filterRoles(roles, ignore)
	// generate the roles required by Lagoon
	required := generateRoles(log, groups, projectNames, groupProjectsMap)
	// calculate roles to add/remove
	toCreate, toDelete := calculateRoleDiff(existing, required)
	var err error
	for _, name := range toDelete {
		if dryRun {
			log.Info("dry run mode: not deleting role", zap.String("name", name))
			continue
		}
		err = o.DeleteRole(ctx, name)
		if err != nil {
			log.Warn("couldn't delete role", zap.Error(err))
			continue
		}
		log.Info("deleted role", zap.String("name", name))
	}
	for name, role := range toCreate {
		if dryRun {
			log.Info("dry run mode: not creating role", zap.String("name", name))
			continue
		}
		err = o.CreateRole(ctx, name, &role)
		if err != nil {
			log.Warn("couldn't create role", zap.Error(err))
			continue
		}
		log.Info("created role", zap.String("name", name))
	}
}
