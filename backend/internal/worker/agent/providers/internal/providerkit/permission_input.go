package providerkit

import (
	"encoding/json"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Everything that a permission request says.
//
// An approval answers the whole request, so a prompt shows each part of it. The chat shows the title, the command, and
// the files. All other parts stand in PermissionCall.InputJson, and beside the changes of a file in
// RequestedFileChanges.OtherArgumentsJson. The model writes the arguments of a call, so they never replace what the
// permission itself says.

// OtherMembers returns the members of a record without the known ones, in the order of the record. A reader gives as
// known the members that its prompt shows, and the ones that change nothing for the user. So a member that a later
// version of a program adds shows without a change of the reader. A null and an empty value say nothing. A false stays,
// because it can turn a protection off.
func OtherMembers(record json.RawMessage, known ...string) *OrderedObject {
	members := ReadOrderedObject(record)
	members.Delete(known...)
	members.DeleteEmpty()
	return members
}

// argumentsMember holds the arguments of a call that cannot stand beside the members of its permission.
const argumentsMember = "arguments"

// PermissionInput returns what a call does as one object: subject, which is what the permission is about, then the
// arguments of the call, and then other, which is what else the permission says. The arguments of a permission that
// says neither stay as they are.
//
// An argument never takes the place of a member of subject or other. A view can also show the first path of an object
// alone, so an argument with the name of a path would hide the permission. When one argument has such a name, all of
// them stand together in one member. An argument that only repeats the path of subject is left out.
//
// Unlike OrderedObject.AddArguments (ordered_object.go), which nests only colliding keys and leaves non-colliding
// arguments flat beside permission fields, PermissionInput nests the entire arguments object whenever any key collides
// with subject, other, or filePathArguments so an untrusted argument cannot shadow a top-level path summary.
func PermissionInput(subject *OrderedObject, arguments json.RawMessage, other *OrderedObject) json.RawMessage {
	reserved := append(subject.Keys(), other.Keys()...)
	if len(reserved) == 0 {
		return arguments
	}
	reserved = append(reserved, filePathArguments...)
	stated := ReadOrderedObject(arguments)
	if file, ok := RawString(subject.Get("path")); ok {
		for _, name := range filePathArguments {
			if text, isText := RawString(stated.Get(name)); isText && IsSameFile(file, text) {
				stated.Delete(name)
			}
		}
	}
	var input OrderedObject
	input.Merge(subject)
	isReserved := func(name string) bool { return slices.Contains(reserved, name) }
	if _, isObject := RawObject(arguments); !isObject && len(arguments) > 0 {
		input.Set(argumentsMember, json.RawMessage(ArgumentsJSON(arguments)))
	} else if slices.ContainsFunc(stated.Keys(), isReserved) {
		input.Set(argumentsMember, stated.Encode())
	} else {
		input.Merge(stated)
	}
	input.Merge(other)
	return input.Encode()
}

// AddToFileChanges adds subject and other of PermissionInput to the arguments that the changes do not show. A view shows
// only these arguments beside the changes of a file.
func AddToFileChanges(requested *leapmuxv1.RequestedFileChanges, subject, other *OrderedObject) {
	if requested != nil {
		requested.OtherArgumentsJson = string(PermissionInput(subject, json.RawMessage(requested.GetOtherArgumentsJson()), other))
	}
}
