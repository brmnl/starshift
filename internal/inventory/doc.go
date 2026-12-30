// Package inventory holds the inventory of servers of one environment and
// selects the servers and the services that a command acts on.
//
// New builds an Inventory from an effective configuration that is valid:
// every server with the keys of its entry and their defaults, the groups
// with their servers, and every service with the servers on which it is
// placed. The placement is the one that the validation of the
// configuration resolved; nothing is resolved a second time.
//
// The functions of an Inventory evaluate the options --servers and
// --services. A command passes the values of the option as it received
// them: one value for each use of the option, or the terms of every use.
// Each value is separated at its commas, so both forms give the same
// result. No value means that the option was not given.
//
//   - SelectServers gives the servers of a command that acts on servers.
//   - OneServer gives the server of a command that acts on exactly one,
//     and ExplicitServers the servers of a command that takes several
//     only when the option names them.
//   - SelectServices gives the services of a command, and
//     UndeclaredServices the names for which a command reads the records
//     of the servers first.
//   - Scope and ScopeOf give the servers and the services of a command
//     that acts on services: the servers that are both selected and used
//     by those services.
//   - Show gives each server with the account that a command prints
//     before it changes a server.
//
// A selection that cannot be resolved without doubt is an error, and so
// is one that leaves nothing to act on. Every such error is a
// *exit.StructuredError with the exit class and the code that the
// specification states. A command returns it as it is, before it
// contacts a server.
//
// The package is pure: it reads no file and no environment variable,
// starts no program and opens no connection.
package inventory
