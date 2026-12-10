# frozen_string_literal: true

require_relative "test_helper"
require "rbs"
# sig/ declares these integrations too; Rails' is outside it.
require "litebackup/integrations/lifecycle"
require "litebackup/integrations/sqlite3"

# Checks sig/litebackup.rbs against the code: every method, attribute, and
# constant it declares exists, and every public method a declared class
# defines itself is declared. rbs validate checks only that the signatures
# are well formed.
class SignaturesTest < Minitest::Test
  SIGNATURE_PATH = File.expand_path("../sig/litebackup.rbs", __dir__)

  # Every class and module declaration in the file, with its Ruby constant path.
  def declarations
    _buffer, _directives, decls = RBS::Parser.parse_signature(File.read(SIGNATURE_PATH))
    found = []
    walk = lambda do |decl, prefix|
      return unless decl.is_a?(RBS::AST::Declarations::Class) || decl.is_a?(RBS::AST::Declarations::Module)

      path = "#{prefix}#{decl.name.to_s.delete_prefix("::")}"
      found << [path, decl]
      declaration_entries(decl).each { |entry| walk.call(entry, "#{path}::") }
    end
    decls.each { |decl| walk.call(decl, "") }
    found
  end

  # The declarations inside a class or module.
  def declaration_entries(decl)
    decl.members # vocabulary:allow RBS owns this name
  end

  def declared_methods(decl)
    declaration_entries(decl).filter_map do |entry|
      case entry
      when RBS::AST::Members::MethodDefinition, RBS::AST::Members::AttrReader # vocabulary:allow RBS owns this name
        [entry.name, entry.kind] # vocabulary:allow RBS owns this name
      end
    end
  end

  def test_declared_names_exist
    declarations.each do |path, decl|
      owner = Object.const_get(path)
      declared_methods(decl).each do |name, scope|
        if scope == :singleton
          assert(owner.respond_to?(name), "#{path}.#{name}")
        elsif name == :initialize
          assert(owner.private_method_defined?(:initialize) || owner.public_method_defined?(:initialize), path)
        else
          assert(owner.public_method_defined?(name), "#{path}##{name}")
        end
      end
      declaration_entries(decl).grep(RBS::AST::Declarations::Constant).each do |constant|
        assert(owner.const_defined?(constant.name.to_s, false), "#{path}::#{constant.name}")
      end
    end
  end

  def test_public_methods_are_declared
    declarations.each do |path, decl|
      owner = Object.const_get(path)
      next unless owner.is_a?(Class)

      declared = declared_methods(decl).filter_map { |name, scope| name if scope == :instance }
      # A method an ancestor declares, such as an adapter's open, or overrides, such as inspect, is not new.
      ancestors = owner.ancestors.drop(1)
      defined = owner.public_instance_methods(false).reject do |name|
        ancestors.any? { |ancestor| ancestor.method_defined?(name) }
      end
      assert_empty(defined - declared, "#{path} defines methods sig/litebackup.rbs does not declare")
    end
  end
end
