package resources

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/lamda-systems/terraform-provider-tenableio/internal/client"
)

// This file holds what a scan configures beyond its name, targets and schedule:
// the generic options every template shares, and the template's own settings.
// The latter are the same scanSettings table a user-defined template uses, so
// both resources offer the same typed blocks.
//
// They differ in one respect. Removing a setting from a template replaces the
// template, because an update keeps what it is not sent. Replacing a scan
// deletes its results, so here a removal only stops Terraform managing the
// setting, and the plan says so.

const scanType = "tenableio_scan"

// scanPermissions are the levels Tenable.io documents for a scan.
var scanPermissions = []int64{0, 16, 32, 64, 128}

type ScanACLModel struct {
	Type        types.String `tfsdk:"type"`
	Permissions types.Int64  `tfsdk:"permissions"`
	Name        types.String `tfsdk:"name"`
	ID          types.Int64  `tfsdk:"id"`
}

type ScanTriggerModel struct {
	Type                   types.String `tfsdk:"type"`
	PeriodicHourlyInterval types.Int64  `tfsdk:"periodic_hourly_interval"`
	Filename               types.String `tfsdk:"filename"`
}

type ScanFilterModel struct {
	Filter  types.String `tfsdk:"filter"`
	Quality types.String `tfsdk:"quality"`
	Value   types.String `tfsdk:"value"`
}

var (
	scanACLType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"type": types.StringType, "permissions": types.Int64Type, "name": types.StringType, "id": types.Int64Type,
	}}
	scanTriggerType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"type": types.StringType, "periodic_hourly_interval": types.Int64Type, "filename": types.StringType,
	}}
	scanFilterType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"filter": types.StringType, "quality": types.StringType, "value": types.StringType,
	}}
)

func (m *ScanResourceModel) settingBlocks() map[settingBlock]*types.Object {
	return map[settingBlock]*types.Object{
		blockDiscovery:  &m.Discovery,
		blockAssessment: &m.Assessment,
		blockReport:     &m.Report,
		blockAdvanced:   &m.Advanced,
		blockAgent:      &m.Agent,
	}
}

// nullCollections gives every collection its element type. The zero values
// carry none, which State.Set rejects.
func (m *ScanResourceModel) nullCollections() {
	m.TagTargets = types.ListNull(types.StringType)
	m.AgentGroupID = types.SetNull(types.StringType)
	m.TargetGroups = types.SetNull(types.Int64Type)
	m.AssetLists = types.SetNull(types.Int64Type)
	m.ACLs = types.SetNull(scanACLType)
	m.Triggers = types.SetNull(scanTriggerType)
	m.Filters = types.SetNull(scanFilterType)
	for block, value := range m.settingBlocks() {
		*value = types.ObjectNull(settingBlockAttrTypes(block))
	}
}

// scanOption is a generic option of a scan that not every template takes, or
// that an update cannot clear.
type scanOption struct {
	name   string
	value  attr.Value
	family templateFamily
	// clearable options are sent empty when the configuration drops them.
	clearable bool
}

func (m *ScanResourceModel) options() []scanOption {
	return []scanOption{
		{"agent_group_id", m.AgentGroupID, familyAgent, true},
		{"agent_scan_launch_type", m.AgentScanLaunchType, familyAgent, false},
		{"triggers", m.Triggers, familyAgent, true},
		{"target_groups", m.TargetGroups, familyNetwork, true},
		{"asset_lists", m.AssetLists, familyNetwork, true},
		{"target_network_uuid", m.TargetNetworkUUID, familyNetwork, false},
		{"tag_targets_ip_selection", m.TagTargetsIPSelection, familyNetwork, false},
		{"use_tag_rules_as_targets", m.UseTagRulesAsTargets, familyNetwork, false},
		{"sms", m.SMS, familyNetwork, true},
		{"filters", m.Filters, familyAny, true},
		{"filter_type", m.FilterType, familyAny, false},
		{"include_aggregate", m.IncludeAggregate, familyAny, false},
		{"acls", m.ACLs, familyAny, false},
	}
}

func scanOptionAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"agent_group_id": schema.SetAttribute{
			Description: "UUIDs of the agent groups to scan (the `uuid` of a `tenableio_agent_group`, not its `id`). " +
				"An agent scan needs this or `tag_targets`. Agent templates only.",
			Optional:    true,
			ElementType: types.StringType,
		},
		"agent_scan_launch_type": schema.StringAttribute{
			Description: "Whether an agent scan runs in a scan window (`scheduled`) or when a rule in `triggers` " +
				"matches (`triggered`). Agent templates only.",
			Optional:   true,
			Validators: []validator.String{OneOf("scheduled", "triggered")},
		},
		"triggers": schema.SetNestedAttribute{
			Description: "What launches an agent scan whose `agent_scan_launch_type` is `triggered`. Agent templates only.",
			Optional:    true,
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					Description: "`periodic` or `file-exists`.",
					Required:    true,
					Validators:  []validator.String{OneOf("periodic", "file-exists")},
				},
				"periodic_hourly_interval": schema.Int64Attribute{
					Description: "Hours between launches, at least 12. Required by `periodic`.",
					Optional:    true,
				},
				"filename": schema.StringAttribute{
					Description: "Name of the file whose creation launches the scan. Required by `file-exists`.",
					Optional:    true,
					Validators:  []validator.String{NoSurroundingWhitespace()},
				},
			}},
		},
		"target_groups": schema.SetAttribute{
			Description: "IDs of the target groups to scan. Network templates only.",
			Optional:    true,
			ElementType: types.Int64Type,
		},
		"asset_lists": schema.SetAttribute{
			Description: "IDs of the asset lists to scan. Network templates only.",
			Optional:    true,
			ElementType: types.Int64Type,
		},
		"target_network_uuid": schema.StringAttribute{
			Description: "Routes each target to a scanner group automatically, by the scan routes configured in this " +
				"network (`00000000-0000-0000-0000-000000000000` for the default one). Conflicts with `scanner_id`. " +
				"Network templates only.",
			Optional:   true,
			Validators: []validator.String{NoSurroundingWhitespace()},
		},
		"tag_targets_ip_selection": schema.Int64Attribute{
			Description: "Which addresses of tagged assets to scan: `2` for external (public), `3` for internal " +
				"(private). Network templates only.",
			Optional:   true,
			Validators: []validator.Int64{Int64Between(2, 3)},
		},
		"use_tag_rules_as_targets": schema.Int64Attribute{
			Description: "What `tag_targets` selects: `0` for existing assets that carry a tag, `1` for every address " +
				"that matches a tag's IPv4, IPv6 or DNS rules. Network templates only.",
			Optional:   true,
			Validators: []validator.Int64{Int64Between(0, 1)},
		},
		"include_aggregate": schema.BoolAttribute{
			Description: "Whether the results appear in workbenches, dashboards and reports.",
			Optional:    true,
		},
		"sms": schema.StringAttribute{
			Description: "Comma-separated phone numbers to notify on scan completion. Network templates only.",
			Optional:    true,
			Validators:  []validator.String{NoSurroundingWhitespace()},
		},
		"filters": schema.SetNestedAttribute{
			Description: "Restricts email and SMS notifications to scans with matching results.",
			Optional:    true,
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"filter": schema.StringAttribute{
					Description: "The result attribute to match, for example `plugin_id`.",
					Required:    true,
				},
				"quality": schema.StringAttribute{
					Description: "The operator, for example `eq`.",
					Required:    true,
				},
				"value": schema.StringAttribute{
					Description: "The value to match.",
					Required:    true,
				},
			}},
		},
		"filter_type": schema.StringAttribute{
			Description: "Whether a notification needs every entry of `filters` to match (`and`) or any one (`or`).",
			Optional:    true,
			Validators:  []validator.String{OneOf("and", "or")},
		},
		"acls": schema.SetNestedAttribute{
			Description: "Who may use the scan. The list is sent as written, so include the owner's entry " +
				"(`permissions = 128`) and a `default` entry. Changes made outside Terraform are not detected.",
			Optional: true,
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"type": schema.StringAttribute{
					Description: "`default` (everyone else), `user` or `group`.",
					Required:    true,
					Validators:  []validator.String{OneOf("default", "user", "group")},
				},
				"permissions": schema.Int64Attribute{
					Description: "`0` no access, `16` can view, `32` can execute, `64` can edit, `128` owner.",
					Required:    true,
				},
				"name": schema.StringAttribute{
					Description: "The user or group. Required unless `type` is `default`.",
					Optional:    true,
					Validators:  []validator.String{NoSurroundingWhitespace()},
				},
				"id": schema.Int64Attribute{
					Description: "The user's or group's numeric ID.",
					Optional:    true,
				},
			}},
		},
		"launch_now": schema.BoolAttribute{
			Description: "Launch the scan as soon as Terraform creates it. Only read on create: changing it later " +
				"launches nothing.",
			Optional: true,
		},
	}
}

func (r *ScanResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config ScanResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	diags := &resp.Diagnostics

	validateModes(diags, config.settingBlocks())
	validateDependencies(diags, config.settingBlocks())
	if isSet(config.PolicyID) {
		rejectSettingsWithPolicy(diags, &config)
	}
	if isSet(config.TargetNetworkUUID) && isSet(config.ScannerID) {
		diags.AddAttributeError(path.Root("target_network_uuid"), "Conflicting Scanner Selection",
			"target_network_uuid routes targets to scanners automatically, and scanner_id picks one scanner. Set only one of them.")
	}
	validateTriggers(ctx, diags, &config)
	validateACLs(ctx, diags, config.ACLs)
}

// rejectSettingsWithPolicy refuses template settings on a scan that takes them
// from a user-defined template. The docs do not say which of the two would win.
func rejectSettingsWithPolicy(diags *diag.Diagnostics, m *ScanResourceModel) {
	for _, block := range settingBlockOrder {
		if (*m.settingBlocks()[block]).IsNull() {
			continue
		}
		diags.AddAttributeError(path.Root(string(block)), "Settings Conflict With policy_id",
			fmt.Sprintf("policy_id makes the scan take its settings from a user-defined scan template, and Tenable.io "+
				"does not document whether settings on the scan itself would override them.\n\n"+
				"Move the %s block to that template (tenableio_scan_template_custom), or remove policy_id.", block))
	}
}

func validateTriggers(ctx context.Context, diags *diag.Diagnostics, config *ScanResourceModel) {
	launch := config.AgentScanLaunchType
	if isSet(config.Triggers) && !launch.IsUnknown() && launch.ValueString() != "triggered" {
		diags.AddAttributeError(path.Root("triggers"), "Triggers Need a Triggered Scan",
			"Tenable.io uses triggers only when agent_scan_launch_type is \"triggered\". Set that as well.")
	}
	triggers, d := objectsIn[ScanTriggerModel](ctx, config.Triggers)
	diags.Append(d...)
	for _, t := range triggers {
		interval, filename := t.PeriodicHourlyInterval, t.Filename
		switch t.Type.ValueString() {
		case "periodic":
			if interval.IsNull() || isSet(interval) && interval.ValueInt64() < 12 || !filename.IsNull() {
				diags.AddAttributeError(path.Root("triggers"), "Invalid Periodic Trigger",
					"A periodic trigger takes periodic_hourly_interval, which must be at least 12, and no filename.")
			}
		case "file-exists":
			if filename.IsNull() || !interval.IsNull() {
				diags.AddAttributeError(path.Root("triggers"), "Invalid File Trigger",
					"A file-exists trigger takes filename, and no periodic_hourly_interval.")
			}
		}
	}
}

func validateACLs(ctx context.Context, diags *diag.Diagnostics, set types.Set) {
	acls, d := objectsIn[ScanACLModel](ctx, set)
	diags.Append(d...)
	for _, a := range acls {
		if isSet(a.Permissions) && !slices.Contains(scanPermissions, a.Permissions.ValueInt64()) {
			diags.AddAttributeError(path.Root("acls"), "Invalid Scan Permission",
				fmt.Sprintf("%d is not a scan permission. Use 0 (no access), 16 (can view), 32 (can execute), "+
					"64 (can edit) or 128 (owner).", a.Permissions.ValueInt64()))
		}
		if a.Type.IsUnknown() || a.Type.IsNull() {
			continue
		}
		isDefault := a.Type.ValueString() == "default"
		if isDefault && (!a.Name.IsNull() || !a.ID.IsNull()) {
			diags.AddAttributeError(path.Root("acls"), "Invalid Default Permission",
				"The default entry applies to everyone without an entry of their own, so it takes no name or id.")
		}
		if !isDefault && a.Name.IsNull() {
			diags.AddAttributeError(path.Root("acls"), "Permission Without a Name",
				fmt.Sprintf("A %s entry needs the name of the %s.", a.Type.ValueString(), a.Type.ValueString()))
		}
	}
}

// objectsIn returns the known elements of a set of objects.
func objectsIn[T any](ctx context.Context, set types.Set) ([]T, diag.Diagnostics) {
	if set.IsNull() || set.IsUnknown() {
		return nil, nil
	}
	var (
		out   []T
		diags diag.Diagnostics
	)
	for _, element := range set.Elements() {
		object, ok := element.(types.Object)
		if !ok || object.IsNull() || object.IsUnknown() {
			continue
		}
		var item T
		diags.Append(object.As(ctx, &item, basetypes.ObjectAsOptions{})...)
		out = append(out, item)
	}
	return out, diags
}

func (r *ScanResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan ScanResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Unknown counts as set: during planning it is the id of a template that
	// does not exist yet.
	if !plan.PolicyID.IsNull() {
		rejectSettingsWithPolicy(&resp.Diagnostics, &plan)
	}
	if !plan.TargetNetworkUUID.IsNull() && !plan.ScannerID.IsNull() {
		// The plan carries the previous scanner over, which auto-routing replaces.
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("scanner_id"), types.Int64Null())...)
	}
	if !req.State.Raw.IsNull() {
		var state ScanResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		warnUnmanaged(&resp.Diagnostics, &state, &plan)
	}
	r.checkFamily(ctx, &resp.Diagnostics, &plan)
}

// warnUnmanaged lists what state tracks and the configuration leaves out, which
// after an import is every setting still to be copied into the configuration.
func warnUnmanaged(diags *diag.Diagnostics, state, plan *ScanResourceModel) {
	var dropped []string
	if plan.PolicyID.IsNull() {
		for _, p := range removedSettings(state.settingBlocks(), plan.settingBlocks()) {
			dropped = append(dropped, p.String())
		}
	}
	after := plan.options()
	for i, before := range state.options() {
		if !before.clearable && isSet(before.value) && after[i].value.IsNull() {
			dropped = append(dropped, before.name)
		}
	}
	if len(dropped) == 0 {
		return
	}
	diags.AddWarning("Scan Settings Missing From the Configuration",
		fmt.Sprintf("The scan %q has settings that the configuration does not set: %s.\n\n"+
			"Applying this plan stops Terraform managing them. Tenable.io does not document whether an update keeps "+
			"or resets a scan setting it is not sent, so their values afterwards are not guaranteed. To keep a value, "+
			"add it to the configuration; to change it, set the new value rather than removing it.",
			state.Name.ValueString(), sortedList(dropped)))
}

// checkFamily rejects settings documented only for the other kind of template,
// which Tenable.io would silently discard.
func (r *ScanResource) checkFamily(ctx context.Context, diags *diag.Diagnostics, plan *ScanResourceModel) {
	configured := configuredSettings(plan.settingBlocks())
	var options []scanOption
	for _, o := range plan.options() {
		if o.family != familyAny && !o.value.IsNull() {
			options = append(options, o)
		}
	}
	if r.client == nil || !isSet(plan.TemplateUUID) || len(configured)+len(options) == 0 {
		return
	}

	list, err := r.client.ListTemplates(ctx, client.TemplateTypeScan)
	if err != nil {
		// The keys can create a scan without being allowed to list templates.
		if !client.IsForbidden(err) {
			diags.AddError("Error Listing Tenable-Provided Templates", err.Error())
		}
		return
	}
	index := slices.IndexFunc(list.Templates, func(t client.Template) bool {
		return t.UUID == plan.TemplateUUID.ValueString()
	})
	if index < 0 {
		return
	}
	template := list.Templates[index]
	isAgent := template.IsAgent != nil && *template.IsAgent
	wanted, kind := "agent", "a network template"
	if isAgent {
		wanted, kind = "network", "an agent template"
	}
	reject := func(at path.Path, label string) {
		diags.AddAttributeError(at, "Setting Not Available for This Template",
			fmt.Sprintf("%s is documented only for %s templates, and %q is %s. Tenable.io discards a setting the "+
				"template does not define, so this one would never take effect.", label, wanted, template.Title, kind))
	}
	for _, s := range familyMismatches(configured, isAgent) {
		reject(s.path(), s.label())
	}
	for _, o := range options {
		if (o.family == familyAgent) != isAgent {
			reject(path.Root(o.name), o.name)
		}
	}
}

// scanRequest builds the settings of a create or an update. prior is nil on
// create; on update it decides which lists have to be cleared explicitly.
func scanRequest(ctx context.Context, plan, prior *ScanResourceModel) (client.ScanSettings, diag.Diagnostics) {
	var diags diag.Diagnostics
	if prior == nil {
		prior = &ScanResourceModel{}
		prior.nullCollections()
	}

	// ValueInt64 and ValueString are zero for a null or unknown attribute, and
	// omitempty then leaves the field out.
	settings := client.ScanSettings{
		Name:              plan.Name.ValueString(),
		Description:       plan.Description.ValueString(),
		Enabled:           plan.Enabled.ValueBool(),
		PolicyID:          int(plan.PolicyID.ValueInt64()),
		FolderID:          int(plan.FolderID.ValueInt64()),
		ScannerID:         int(plan.ScannerID.ValueInt64()),
		TextTargets:       plan.TextTargets.ValueString(),
		FileTargets:       plan.FileTargets.ValueString(),
		Launch:            plan.Launch.ValueString(),
		Starttime:         plan.Starttime.ValueString(),
		RRules:            plan.RRules.ValueString(),
		Timezone:          plan.Timezone.ValueString(),
		Emails:            plan.Emails.ValueString(),
		ScanTimeWindow:    int(plan.ScanTimeWindow.ValueInt64()),
		AgentLaunchType:   plan.AgentScanLaunchType.ValueString(),
		FilterType:        plan.FilterType.ValueString(),
		TargetNetworkUUID: plan.TargetNetworkUUID.ValueString(),
		IncludeAggregate:  plan.IncludeAggregate.ValueBoolPointer(),
		TagIPSelection:    plan.TagTargetsIPSelection.ValueInt64Pointer(),
		TagRulesAsTargets: plan.UseTagRulesAsTargets.ValueInt64Pointer(),
		SMS:               plan.SMS.ValueStringPointer(),
		Template:          settingsRequest(configuredSettings(plan.settingBlocks())),
	}
	if settings.SMS == nil && isSet(prior.SMS) {
		settings.SMS = new(string)
	}
	if !plan.TagTargets.IsNull() {
		diags.Append(plan.TagTargets.ElementsAs(ctx, &settings.TagTargets, false)...)
	}

	diags.Append(setRequest(ctx, plan.AgentGroupID, prior.AgentGroupID, &settings.AgentGroupIDs)...)
	diags.Append(setRequest(ctx, plan.TargetGroups, prior.TargetGroups, &settings.TargetGroups)...)
	diags.Append(setRequest(ctx, plan.AssetLists, prior.AssetLists, &settings.AssetLists)...)

	triggers, d := objectsIn[ScanTriggerModel](ctx, plan.Triggers)
	diags.Append(d...)
	if isSet(plan.Triggers) || isSet(prior.Triggers) {
		settings.Triggers = make([]client.ScanTrigger, 0, len(triggers))
	}
	for _, t := range triggers {
		settings.Triggers = append(settings.Triggers, client.ScanTrigger{
			Type: t.Type.ValueString(),
			Options: client.ScanTriggerOptions{
				PeriodicHourlyInterval: t.PeriodicHourlyInterval.ValueInt64(),
				Filename:               t.Filename.ValueString(),
			},
		})
	}

	filters, d := objectsIn[ScanFilterModel](ctx, plan.Filters)
	diags.Append(d...)
	if isSet(plan.Filters) || isSet(prior.Filters) {
		settings.NotificationFilters = make([]client.ScanFilter, 0, len(filters))
	}
	for _, f := range filters {
		settings.NotificationFilters = append(settings.NotificationFilters, client.ScanFilter{
			Filter: f.Filter.ValueString(), Quality: f.Quality.ValueString(), Value: f.Value.ValueString(),
		})
	}

	// Never cleared by sending an empty list: that could take the owner's own
	// access away.
	acls, d := objectsIn[ScanACLModel](ctx, plan.ACLs)
	diags.Append(d...)
	for _, a := range acls {
		acl := client.ScanACL{
			Type:        a.Type.ValueString(),
			Permissions: a.Permissions.ValueInt64(),
			Name:        a.Name.ValueStringPointer(),
			DisplayName: a.Name.ValueStringPointer(),
			ID:          a.ID.ValueInt64Pointer(),
		}
		if acl.Type != "default" {
			acl.Owner = new(int64)
			if acl.Permissions == 128 {
				*acl.Owner = 1
			}
		}
		settings.ACLs = append(settings.ACLs, acl)
	}
	return settings, diags
}

// setRequest reads a set into target. A set that state tracks and the plan drops
// becomes an empty list, which clears it.
func setRequest[T any](ctx context.Context, plan, prior types.Set, target *[]T) diag.Diagnostics {
	if isSet(plan) {
		return plan.ElementsAs(ctx, target, false)
	}
	if isSet(prior) {
		*target = []T{}
	}
	return nil
}

// scanConfig is what GET /editor/scan/{id} reports, reduced to the values that
// can be compared with a configuration.
//
// The docs publish the form's layout only by example, so a value is used only
// when it is one the setting is documented to take. Everything else counts as
// not reported. That includes an empty value, which a form shows both for a
// cleared setting and for one that was never set. The alternative would be a
// diff that never settles.
type scanConfig struct {
	*client.EditorSettings
}

func (c scanConfig) Setting(key string) *string {
	reported := c.EditorSettings.Setting(key)
	if reported == nil || *reported == "" {
		return nil
	}
	s, known := settingByKey[key]
	if !known {
		return reported
	}
	switch s.kind {
	case kindYesNo:
		switch strings.ToLower(*reported) {
		case "yes", "true":
			return new("yes")
		case "no", "false":
			return new("no")
		}
		return nil
	case kindChoice:
		if !slices.Contains(s.choices, *reported) {
			return nil
		}
	case kindNumber, kindInteger:
		if _, err := strconv.ParseInt(*reported, 10, 64); err != nil {
			return nil
		}
	}
	return reported
}

// number returns a reported positive integer, or nil.
func (c scanConfig) number(key string) *int {
	reported := c.Setting(key)
	if reported == nil {
		return nil
	}
	n, err := strconv.Atoi(*reported)
	if err != nil || n <= 0 {
		return nil
	}
	return &n
}

var settingByKey = func() map[string]scanSetting {
	byKey := make(map[string]scanSetting, len(scanSettings))
	for _, s := range scanSettings {
		byKey[s.key] = s
	}
	return byKey
}()

// readScanConfig refreshes state from the scan's configuration. Only what state
// tracks is refreshed, apart from the description.
func readScanConfig(ctx context.Context, state *ScanResourceModel, config scanConfig) diag.Diagnostics {
	diags := readSettingBlocks(state.settingBlocks(), config)
	state.Description = readReportedString(state.Description, config.Setting("description"))
	if isSet(state.ScanTimeWindow) {
		state.ScanTimeWindow = readReportedInt64(state.ScanTimeWindow, config.number("scan_time_window"))
	}
	if reported := config.Setting("include_aggregate"); isSet(state.IncludeAggregate) && reported != nil {
		if value, err := strconv.ParseBool(*reported); err == nil {
			state.IncludeAggregate = types.BoolValue(value)
		}
	}
	for key, set := range map[string]*types.Set{
		"agent_group_id": &state.AgentGroupID,
		"target_groups":  &state.TargetGroups,
		"asset_lists":    &state.AssetLists,
	} {
		if isSet(*set) {
			diags.Append(readList(ctx, set, config.Lists[key])...)
		}
	}
	return diags
}

// readList adopts a reported list, unless it is empty or holds something other
// than the set's element type.
func readList(ctx context.Context, set *types.Set, reported []string) diag.Diagnostics {
	if len(reported) == 0 {
		return nil
	}
	if set.ElementType(ctx) == types.StringType {
		value, diags := types.SetValueFrom(ctx, types.StringType, reported)
		*set = value
		return diags
	}
	ids := make([]int64, len(reported))
	for i, text := range reported {
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil
		}
		ids[i] = id
	}
	value, diags := types.SetValueFrom(ctx, types.Int64Type, ids)
	*set = value
	return diags
}

// adoptSettings records in state every setting whose value differs from the
// template's default, so that the first plan after an import shows the ones the
// configuration is missing. Everything at its default stays untracked.
func adoptSettings(blocks map[settingBlock]*types.Object, config, defaults settingReporter) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, block := range settingBlockOrder {
		attributes := map[string]attr.Value{}
		for _, s := range settingsInBlock[block] {
			attributes[s.attribute()] = nullValue(s.attrType())
		}
		adopted := false
		adopt := func(s scanSetting) {
			reported, initial := config.Setting(s.key), defaults.Setting(s.key)
			if reported == nil || initial == nil || *reported == *initial {
				return
			}
			if value, ok := s.decode(*reported); ok && isSet(value) {
				attributes[s.attribute()] = value
				adopted = true
			}
		}

		// A preconfigured mode decides every other setting of its block, and a
		// configuration may not combine the two.
		mode := config.Setting(string(block) + "_mode")
		preconfigured := mode != nil && *mode != "Custom"
		for _, s := range settingsInBlock[block] {
			if preconfigured && s.attribute() != "mode" {
				continue
			}
			if s.key == "report_paranoia" {
				if override := config.Setting("override_accuracy"); override == nil || *override != "yes" {
					continue
				}
			}
			adopt(s)
		}
		if !adopted {
			continue
		}
		value, d := types.ObjectValue(settingBlockAttrTypes(block), attributes)
		diags.Append(d...)
		*blocks[block] = value
	}
	return diags
}

func nullValue(t attr.Type) attr.Value {
	switch t {
	case types.BoolType:
		return types.BoolNull()
	case types.Int64Type:
		return types.Int64Null()
	default:
		return types.StringNull()
	}
}
