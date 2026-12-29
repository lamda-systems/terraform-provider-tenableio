package resources

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// uuidPattern accepts the standard form and Tenable.io's longer one, which runs
// extra hex digits on after the last group and may carry a "template-" prefix.
var uuidPattern = regexp.MustCompile(`^(template-)?[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12,}$`)

func parseNumericID(id string) (int, bool) {
	n, err := strconv.Atoi(id)
	return n, err == nil && n > 0
}

// numericImportID parses the import ID of an object the API addresses only by
// number. noun names the object and dataSource the data source that lists it, so
// the error says what to pass and where to find it.
func numericImportID(diags *diag.Diagnostics, noun, dataSource, id string) (int, bool) {
	n, ok := parseNumericID(id)
	if !ok {
		detail := fmt.Sprintf("A %s is imported by its numeric id, for example 42, but got %q.", noun, id)
		if uuidPattern.MatchString(id) {
			detail += fmt.Sprintf(" That is a uuid, which Tenable.io does not accept for a %s.", noun)
		}
		diags.AddError("Invalid Import ID", detail+fmt.Sprintf("\n\nThe %s data source lists the ids.", dataSource))
	}
	return n, ok
}

// importRef checks the import ID of an object the API addresses by number or by
// uuid alike. Anything else, usually a name, is rejected before it is sent.
func importRef(diags *diag.Diagnostics, noun, dataSource, id string) bool {
	if _, ok := parseNumericID(id); ok || uuidPattern.MatchString(id) {
		return true
	}
	diags.AddError("Invalid Import ID", fmt.Sprintf(
		"A %s is imported by its numeric id or its uuid, but %q is neither.\n\n"+
			"The %s data source lists the ids.", noun, id, dataSource))
	return false
}
