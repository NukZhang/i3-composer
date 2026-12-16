package pbc;

import com.tngtech.archunit.core.importer.*;
import org.junit.jupiter.api.Test;
import static com.tngtech.archunit.lang.syntax.ArchRuleDefinition.noClasses;
import static com.tngtech.archunit.library.dependencies.SlicesRuleDefinition.slices;
import static org.junit.jupiter.api.Assertions.assertTrue;

class ModuleBoundaryTest {
  @Test void checksCompiledDependencies() {
    var classes = new ClassFileImporter().withImportOption(new ImportOption.DoNotIncludeTests())
        .importPackages("pbc.modules");
    noClasses().that().resideInAPackage("pbc.modules..").should().dependOnClassesThat()
        .resideInAPackage("pbc.integrations..").check(classes);
    slices().matching("pbc.modules.(*)..").should().beFreeOfCycles().check(classes);
    noClasses().that().resideInAPackage("..controller..").should().dependOnClassesThat()
        .resideInAnyPackage("..repository..","..domain..","org.springframework.jdbc..").check(classes);
    noClasses().that().resideInAPackage("..domain..").should().dependOnClassesThat()
        .resideInAnyPackage("..controller..","..service..","..dto..","..repository..","org.springframework..")
        .check(classes);
    for (var source : classes) {
      String module = source.getPackageName().split("[.]")[2];
      for (var dependency : source.getDirectDependenciesFromSelf()) {
        String target = dependency.getTargetClass().getPackageName();
        if (target.startsWith("pbc.modules.") && !target.startsWith("pbc.modules."+module+".")) {
          assertTrue(target.matches("pbc[.]modules[.][^.]+[.](api|dto|event)([.].*)?"),
              dependency.getDescription());
        }
      }
    }
  }
}
