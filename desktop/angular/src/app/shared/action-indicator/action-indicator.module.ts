import { CommonModule } from "@angular/common";
import { NgModule } from "@angular/core";
import { IndicatorComponent } from "./indicator";
import { CommonPipesModule } from "../pipes";

@NgModule({
  imports: [
    CommonModule,
    CommonPipesModule,
  ],
  declarations: [
    IndicatorComponent,
  ]
})
export class ActionIndicatorModule { }
